package daemon

import (
	"archive/zip"
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"zmora/internal/core"
	"zmora/internal/memory"
	"zmora/internal/skill"
)

// Global search, human export and import. One rule holds for all three: a
// person reaches their own things; an owner reaches everybody's, the same
// scope the pages use. Nothing here reads a secret: no tokens, keys,
// provider credentials, account connections, push subscriptions or plugin
// code ever enter an export, and an import never overwrites a note or a
// skill that is already there.

// SearchHit is one thing global search found.
type SearchHit struct {
	Kind    string `json:"kind"` // chat, task, memory, note, skill
	Title   string `json:"title"`
	Snippet string `json:"snippet"`
	Path    string `json:"path"`
	Profile string `json:"profile"`
	TS      string `json:"ts,omitempty"`
	// Archived marks a chat its person archived: still findable, said so.
	Archived bool `json:"archived,omitempty"`
	score    int
	terms    int
}

// SearchPage is /search.
type SearchPage struct {
	Shell
	Query string
	Hits  []SearchHit
	// Counts by kind, for the line under the heading.
	Counts map[string]int
}

// visibleProfiles is whose things this scope may search or export: the
// profile being shown, else everybody an owner may see, else themselves.
func (e *Engine) visibleProfiles(sc scope) []string {
	if sc.showing != "" {
		return []string{sc.showing}
	}
	if !sc.me.Owner {
		if sc.me.Name == "" {
			return nil
		}
		return []string{sc.me.Name}
	}
	var out []string
	for _, p := range e.cfg.Settings.Config().People {
		out = append(out, p.Name)
	}
	return out
}

func searchTerms(q string) []string {
	var out []string
	for _, w := range strings.Fields(strings.ToLower(q)) {
		if w = strings.Trim(w, `"'`); len(w) >= 2 && !slices.Contains(out, w) {
			out = append(out, w)
		}
	}
	return out
}

// matchScore counts how many query terms a text carries and how often,
// with the title counting double. Zero terms matched is no hit.
func matchScore(terms []string, title, body string) (matched, score int) {
	lt, lb := strings.ToLower(title), strings.ToLower(body)
	for _, term := range terms {
		n := strings.Count(lb, term) + 2*strings.Count(lt, term)
		if n > 0 {
			matched++
			score += min(n, 10)
		}
	}
	return matched, score
}

// snippetAround is the words around the first query term in a text.
func snippetAround(terms []string, text string) string {
	flat := strings.Join(strings.Fields(text), " ")
	lower := strings.ToLower(flat)
	at := -1
	for _, term := range terms {
		if i := strings.Index(lower, term); i >= 0 && (at < 0 || i < at) {
			at = i
		}
	}
	if at < 0 {
		return clipRunes(flat, 220)
	}
	start := max(0, at-90)
	for start > 0 && !utf8.RuneStart(flat[start]) {
		start--
	}
	out := clipRunes(flat[start:], 240)
	if start > 0 {
		out = "…" + out
	}
	return out
}

// retractedRuns are long verbatim runs of what a person forgot, per
// profile. A hit quoting one is left out of search wherever it lives —
// a task, a note, a skill — so forgetting does not leave the words
// findable through the back door. Short or reworded mentions are the
// person's own history and stay.
func (e *Engine) retractedRuns(profiles []string) map[string][]string {
	out := map[string][]string{}
	e.memory.Read(func(st *memory.State) error {
		for _, profile := range profiles {
			for _, r := range st.Retracted(memory.Grant{Profile: profile, ReadShared: true}) {
				if run := normRun(r.Text); len(run) >= 50 {
					out[profile] = append(out[profile], run)
				}
			}
		}
		return nil
	})
	return out
}

func normRun(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(s)), " ")
}

func quotesForgotten(runs map[string][]string, profile, text string) bool {
	if len(runs[profile]) == 0 {
		return false
	}
	norm := normRun(text)
	for _, run := range runs[profile] {
		// Any 40-character verbatim window shared by both, wherever the
		// quote starts: windows of the shorter text, stepped by 10, so a
		// quote of 50+ characters always contains one whole window.
		short, long := norm, run
		if len(run) < len(norm) {
			short, long = run, norm
		}
		for i := 0; i+40 <= len(short); i += 10 {
			if strings.Contains(long, short[i:i+40]) {
				return true
			}
		}
	}
	return false
}

// kbNotes opens a person's knowledge base for the person themselves (or an
// owner looking at them): private folders stay out, and a skills folder
// inside it stays out, exactly as for a task.
func (e *Engine) kbNotes(person string, write bool) (*memory.Notes, error) {
	p, ok := e.cfg.Settings.Config().Person(person)
	if !ok || p.Notes == nil || p.Notes.Folder == "" {
		return nil, errors.New("no knowledge base is set up for " + person)
	}
	except := slices.Clone(p.Notes.Private)
	notes, skills := RealPath(p.Notes.Folder), RealPath(e.skillsDir())
	if core.Within(notes, []string{skills}) {
		return nil, errors.New("the knowledge base folder is inside the skills folder")
	}
	if rel, err := relPath(notes, skills); err == nil && rel != "" {
		except = append(except, rel)
	}
	sc := memory.NoteScope{Root: p.Notes.Folder, Include: []string{"."}, Exclude: except, Changelog: p.Notes.Changelog}
	if write {
		sc.Write = []string{"."}
		if sc.Changelog == "" {
			sc.Changelog = defaultChangelog(except)
			if set, err := e.cfg.Settings.SetNotesChangelog(person, sc.Changelog); err == nil && set {
				e.noteChange(person, "set the knowledge base changelog of %s to %s (an import needed it)", person, sc.Changelog)
			}
		}
	}
	return memory.OpenNotes(sc)
}

// globalSearch searches chats, tasks, memory, knowledge-base notes and
// skills for one scope. Memory goes through the grant, so retracted and
// suppressed records never surface; other kinds quoting forgotten words
// verbatim are dropped too.
func (e *Engine) globalSearch(sc scope, query string, limit int) []SearchHit {
	terms := searchTerms(query)
	if len(terms) == 0 || limit <= 0 {
		return nil
	}
	profiles := e.visibleProfiles(sc)
	forgotten := e.retractedRuns(profiles)
	var hits []SearchHit
	add := func(h SearchHit, body string) {
		matched, score := matchScore(terms, h.Title, body)
		if matched == 0 || quotesForgotten(forgotten, h.Profile, h.Title+" "+body) {
			return
		}
		h.terms, h.score = matched, score
		h.Snippet = snippetAround(terms, body)
		hits = append(hits, h)
	}

	all := e.Tasks()
	by := make(map[string]core.Task, len(all))
	for _, t := range all {
		by[t.ID] = t
	}
	for _, t := range all {
		if !sc.sees(t.Profile) {
			continue
		}
		var b strings.Builder
		b.WriteString(core.Said(t.Spec))
		if t.Result != nil {
			b.WriteString("\n" + t.Result.Summary)
		}
		if t.Detail != "" {
			b.WriteString("\n" + t.Reason + ": " + t.Detail)
		}
		kind, link, archived := "task", "/tasks/"+t.ID, false
		if t.Spec.Chat {
			kind = "chat"
			if root := chatRoot(by, t.ID); root != "" {
				link = "/c/" + root
				// Hidden is out of search; archived stays findable, labelled.
				switch s := e.ChatVisibility(t.Profile, root); s {
				case ChatHidden:
					continue
				case ChatArchived:
					archived = true
				}
			}
		}
		add(SearchHit{Kind: kind, Title: cmp.Or(t.Spec.Goal, firstLine(core.Said(t.Spec)), "Task"),
			Path: link, Profile: t.Profile, TS: t.UpdatedAt, Archived: archived}, b.String())
	}

	for _, profile := range profiles {
		g := memory.Grant{Profile: profile, ReadShared: true}
		var recs []memory.Record
		e.memory.Read(func(st *memory.State) error { recs = st.List(g); return nil })
		for _, r := range recs {
			if r.Superseded != "" || (r.Profile == memory.Shared && profile != profiles[0]) {
				continue // shared once, and not what a person decided against
			}
			add(SearchHit{Kind: "memory", Title: cmp.Or(r.Subject, r.Kind), Path: "/memory?q=" + queryEscape(firstWords(r.Text)),
				Profile: profile, TS: r.TS}, r.Text)
		}
		if n, err := e.kbNotes(profile, false); err == nil {
			if found, err := n.Search(query, 20); err == nil {
				for _, p := range found.Passages {
					add(SearchHit{Kind: "note", Title: cmp.Or(p.Heading, p.Path), Path: "/note?profile=" + queryEscape(profile) + "&path=" + queryEscape(p.Path),
						Profile: profile}, p.Path+"\n"+p.Text)
				}
			}
			n.Close()
		}
		e.mu.Lock()
		for _, x := range e.learned.Skills().List(profile) {
			if x.Profile == skill.Shared && profile != profiles[0] {
				continue
			}
			add(SearchHit{Kind: "skill", Title: x.Name + " " + x.Version, Path: "/skills", Profile: profile, TS: x.TS},
				x.Description+"\n"+x.Body)
		}
		e.mu.Unlock()
	}

	slices.SortFunc(hits, func(a, b SearchHit) int {
		if a.terms != b.terms {
			return cmp.Compare(b.terms, a.terms)
		}
		if a.score != b.score {
			return cmp.Compare(b.score, a.score)
		}
		return cmp.Compare(b.TS, a.TS)
	})
	// One hit per place: a chat with three matching turns is one result.
	seen := map[string]bool{}
	out := hits[:0]
	for _, h := range hits {
		key := h.Kind + "|" + h.Path + "|" + h.Title
		if h.Kind == "memory" || h.Kind == "note" {
			key += "|" + h.Snippet
		}
		if !seen[key] {
			seen[key] = true
			out = append(out, h)
		}
	}
	return out[:min(len(out), limit)]
}

func firstWords(s string) string {
	f := strings.Fields(s)
	return strings.Join(f[:min(len(f), 4)], " ")
}

func queryEscape(s string) string {
	r := strings.NewReplacer(" ", "+", "&", "%26", "#", "%23", "?", "%3f", "=", "%3d", "+", "%2b")
	return r.Replace(s)
}

// Export is one person's things, as a person would take them away.
type Export struct {
	Format     string         `json:"format"` // zmora-export/1
	Person     string         `json:"person"`
	ExportedAt string         `json:"exported_at"`
	Chats      []ExportChat   `json:"chats,omitempty"`
	Tasks      []ExportTask   `json:"tasks,omitempty"`
	Memory     []ExportMemory `json:"memory,omitempty"`
	Skills     []ExportSkill  `json:"skills,omitempty"`
	Notes      []ExportNote   `json:"notes,omitempty"`
	LeftOut    []string       `json:"left_out,omitempty"` // caps that bit, said plainly
}

type ExportChat struct {
	ID    string       `json:"id"`
	Title string       `json:"title"`
	Turns []ExportTurn `json:"turns"`
}

type ExportTurn struct {
	Said   string `json:"said"`
	Answer string `json:"answer,omitempty"`
	State  string `json:"state"`
	At     string `json:"at,omitempty"`
}

type ExportTask struct {
	ID     string `json:"id"`
	Goal   string `json:"goal"`
	Brief  string `json:"brief,omitempty"`
	State  string `json:"state"`
	Result string `json:"result,omitempty"`
	At     string `json:"at,omitempty"`
}

type ExportMemory struct {
	Kind    string `json:"kind"`
	Text    string `json:"text"`
	Subject string `json:"subject,omitempty"`
	Value   string `json:"value,omitempty"`
	Shared  bool   `json:"shared,omitempty"`
	At      string `json:"at,omitempty"`
}

type ExportSkill struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Status  string `json:"status"`
	Shared  bool   `json:"shared,omitempty"`
	Text    string `json:"text"`
}

type ExportNote struct {
	Path string `json:"path"`
	Text string `json:"text"`
}

const (
	exportNotesMost = 2000
	exportBytesMost = 32 << 20
)

// exportOf gathers one person's chats, tasks, memory, skills and notes.
// The caller has already checked this scope may see that person.
func (e *Engine) exportOf(person string) Export {
	x := Export{Format: "zmora-export/1", Person: person, ExportedAt: now()}
	all := e.Tasks()
	by := make(map[string]core.Task, len(all))
	for _, t := range all {
		by[t.ID] = t
	}
	chats := map[string]int{}
	for _, t := range all {
		if t.Profile != person {
			continue
		}
		answer := ""
		if t.Result != nil {
			answer = t.Result.Summary
		} else if t.Detail != "" {
			answer = t.Reason + ": " + t.Detail
		}
		if t.Spec.Chat {
			root := chatRoot(by, t.ID)
			if root == "" {
				root = t.ID
			}
			i, ok := chats[root]
			if !ok {
				i = len(x.Chats)
				chats[root] = i
				x.Chats = append(x.Chats, ExportChat{ID: root, Title: cmp.Or(t.Spec.Goal, firstLine(core.Said(t.Spec)))})
			}
			x.Chats[i].Turns = append(x.Chats[i].Turns, ExportTurn{Said: core.Said(t.Spec), Answer: answer, State: t.State, At: t.CreatedAt})
			continue
		}
		if t.Spec.ParentID != "" {
			continue // helpers belong to the task that handed work out
		}
		x.Tasks = append(x.Tasks, ExportTask{ID: t.ID, Goal: t.Spec.Goal, Brief: t.Spec.Brief, State: t.State, Result: answer, At: t.CreatedAt})
	}
	g := memory.Grant{Profile: person, ReadShared: true}
	var recs []memory.Record
	e.memory.Read(func(st *memory.State) error { recs = st.List(g); return nil })
	for _, r := range recs {
		if r.Superseded != "" {
			continue
		}
		x.Memory = append(x.Memory, ExportMemory{Kind: r.Kind, Text: r.Text, Subject: r.Subject, Value: r.Value,
			Shared: r.Profile == memory.Shared, At: r.TS})
	}
	e.mu.Lock()
	for _, s := range e.learned.Skills().List(person) {
		x.Skills = append(x.Skills, ExportSkill{Name: s.Name, Version: s.Version, Status: s.Status,
			Shared: s.Profile == skill.Shared, Text: s.Text})
	}
	e.mu.Unlock()
	if n, err := e.kbNotes(person, false); err == nil {
		defer n.Close()
		entries, err := n.Entries()
		if err == nil {
			total := 0
			for _, en := range entries {
				if len(x.Notes) >= exportNotesMost || total > exportBytesMost {
					x.LeftOut = append(x.LeftOut, fmt.Sprintf("notes past the first %d, or past %d MB in all", exportNotesMost, exportBytesMost>>20))
					break
				}
				if note, err := n.Read(en.Path); err == nil {
					total += len(note.Text)
					x.Notes = append(x.Notes, ExportNote{Path: en.Path, Text: note.Text})
				}
			}
		}
	}
	return x
}

// markdown renders an export for a person to read or keep in a vault.
func (x Export) markdown() string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s — exported from Zmora\n\nExported %s. Chats, tasks, memory, skills and knowledge-base notes. No keys, tokens or account connections are in here.\n", x.Person, x.ExportedAt)
	for _, left := range x.LeftOut {
		fmt.Fprintf(&b, "\nLeft out: %s.\n", left)
	}
	if len(x.Chats) > 0 {
		b.WriteString("\n## Chats\n")
		for _, c := range x.Chats {
			fmt.Fprintf(&b, "\n### %s\n", cmp.Or(c.Title, "Chat"))
			for _, t := range c.Turns {
				fmt.Fprintf(&b, "\n**You** (%s):\n\n%s\n", t.At, t.Said)
				if t.Answer != "" {
					fmt.Fprintf(&b, "\n**Zmora** (%s):\n\n%s\n", t.State, t.Answer)
				}
			}
		}
	}
	if len(x.Tasks) > 0 {
		b.WriteString("\n## Tasks\n")
		for _, t := range x.Tasks {
			fmt.Fprintf(&b, "\n### %s\n\n%s, %s.\n", cmp.Or(t.Goal, "Task"), t.State, t.At)
			if t.Brief != "" && t.Brief != t.Goal {
				fmt.Fprintf(&b, "\n%s\n", t.Brief)
			}
			if t.Result != "" {
				fmt.Fprintf(&b, "\n%s\n", t.Result)
			}
		}
	}
	if len(x.Memory) > 0 {
		b.WriteString("\n## Memory\n")
		for _, m := range x.Memory {
			fmt.Fprintf(&b, "\n- (%s%s) %s\n", m.Kind, map[bool]string{true: ", shared"}[m.Shared], m.Text)
		}
	}
	if len(x.Skills) > 0 {
		b.WriteString("\n## Skills\n")
		for _, s := range x.Skills {
			fmt.Fprintf(&b, "\n### %s %s (%s)\n\n```markdown\n%s\n```\n", s.Name, s.Version, s.Status, strings.TrimSpace(s.Text))
		}
	}
	if len(x.Notes) > 0 {
		b.WriteString("\n## Knowledge-base notes\n")
		for _, n := range x.Notes {
			fmt.Fprintf(&b, "\n### %s\n\n%s\n", n.Path, strings.TrimSpace(n.Text))
		}
	}
	return b.String()
}

// ImportReport says what an import did, in counts a person can check.
type ImportReport struct {
	Notes   int      `json:"notes"`
	Skipped int      `json:"skipped"` // already there, word for word
	Renamed int      `json:"renamed"` // kept beside a different note of the same name
	Skills  int      `json:"skills"`
	LeftOut []string `json:"left_out,omitempty"`
}

const (
	importNotesMost = 2000
	importBytesMost = 32 << 20
)

// importNotes writes notes into a person's knowledge base under prefix.
// A note that is already there word for word is skipped; a different one
// of the same name is kept beside it, never overwritten.
func (e *Engine) importNotes(person, prefix, by string, notes []ExportNote) (ImportReport, error) {
	var rep ImportReport
	if len(notes) == 0 {
		return rep, nil
	}
	n, err := e.kbNotes(person, true)
	if err != nil {
		return rep, err
	}
	defer n.Close()
	g := memory.Grant{Profile: person}
	total := 0
	for _, note := range notes {
		if rep.Notes+rep.Skipped >= importNotesMost || total > importBytesMost {
			rep.LeftOut = append(rep.LeftOut, fmt.Sprintf("notes past the first %d, or past %d MB in all", importNotesMost, importBytesMost>>20))
			break
		}
		total += len(note.Text)
		p := cleanNotePath(path.Join(prefix, note.Path))
		if p == "" {
			rep.Skipped++
			continue
		}
		if err := e.makeImportFolders(person, p); err != nil {
			rep.LeftOut = append(rep.LeftOut, p+": "+err.Error())
			continue
		}
		for tries := 0; ; tries++ {
			existing, err := n.Read(p)
			if err != nil { // not there: write it
				ev, werr := n.Write(g, p, note.Text, "", by, "imported", time.Now())
				if ev.Type != "" {
					_ = e.record(func() ([]core.Event, error) { return one(ev, nil) })
				}
				if werr != nil {
					rep.LeftOut = append(rep.LeftOut, p+": "+werr.Error())
				} else {
					rep.Notes++
				}
				break
			}
			if existing.Text == note.Text {
				rep.Skipped++
				break
			}
			if tries >= 20 {
				rep.LeftOut = append(rep.LeftOut, p+": too many notes of this name already")
				break
			}
			p = renamedNote(p)
			rep.Renamed++
		}
	}
	return rep, nil
}

// makeImportFolders creates the folders an imported note lands in.
// Notes.Write refuses a missing folder on purpose, so the import makes
// them itself — only inside the person's knowledge base, never through a
// link, and never inside a private folder.
func (e *Engine) makeImportFolders(person, p string) error {
	personCfg, ok := e.cfg.Settings.Config().Person(person)
	if !ok || personCfg.Notes == nil || personCfg.Notes.Folder == "" {
		return errors.New("no knowledge base is set up for " + person)
	}
	if private(p, personCfg.Notes.Private) {
		return errors.New("that is in a private folder")
	}
	dir := path.Dir(p)
	if dir == "." {
		return nil
	}
	cur := personCfg.Notes.Folder
	for _, part := range strings.Split(dir, "/") {
		cur = filepath.Join(cur, part)
		if fi, err := os.Lstat(cur); err == nil {
			if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
				return errors.New("a folder on the way is not a plain folder")
			}
			continue
		}
		if err := os.Mkdir(cur, 0o755); err != nil {
			return err
		}
	}
	return nil
}

// cleanNotePath keeps an imported path inside the knowledge base: no
// leading slash, no .., no hidden folders, always .md.
func cleanNotePath(p string) string {
	p = path.Clean("/" + strings.ReplaceAll(p, "\\", "/"))
	p = strings.TrimPrefix(p, "/")
	if p == "" || p == "." {
		return ""
	}
	for _, part := range strings.Split(p, "/") {
		if part == "" || strings.HasPrefix(part, ".") {
			return ""
		}
	}
	if !strings.HasSuffix(strings.ToLower(p), ".md") {
		p += ".md"
	}
	return p
}

func renamedNote(p string) string {
	base := strings.TrimSuffix(p, path.Ext(p))
	return base + "-imported.md"
}

// importSkills writes skill files into the person's own skills folder and
// reads the folder again. A version already there is left as it is.
func (e *Engine) importSkills(person string, skills []ExportSkill) (int, []string) {
	if strings.ContainsAny(person, "/\\") || person == "" || strings.HasPrefix(person, ".") {
		return 0, []string{"skills: nobody by that name"}
	}
	dir := filepath.Join(e.skillsDir(), PeopleSkills, person)
	made := 0
	var left []string
	for _, s := range skills {
		parsed, err := skill.Parse(s.Text)
		if err != nil {
			left = append(left, "skill "+s.Name+": "+err.Error())
			continue
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			left = append(left, "skills: "+err.Error())
			break
		}
		file := filepath.Join(dir, parsed.Name+"@"+parsed.Version+".md")
		if old, err := os.ReadFile(file); err == nil {
			if string(old) != s.Text {
				left = append(left, "skill "+parsed.Ref()+" is already there in different words; left as it is")
			}
			continue
		}
		if err := os.WriteFile(file, []byte(s.Text), 0o644); err != nil {
			left = append(left, "skill "+parsed.Ref()+": "+err.Error())
			continue
		}
		made++
	}
	if made > 0 {
		_ = e.syncSkills()
	}
	return made, left
}

// importExport takes a Zmora export back in: notes return to the
// knowledge base, skills to the person's folder, and chats, tasks and
// memory land as notes under Imported/ so their words are searchable
// without inventing a provenance memory would have to trust.
func (e *Engine) importExport(person, by string, x Export) (ImportReport, error) {
	rep, err := e.importNotes(person, "", by, x.Notes)
	if err != nil {
		return rep, err
	}
	var kept []ExportNote
	if len(x.Chats) > 0 || len(x.Tasks) > 0 {
		kept = append(kept, ExportNote{Path: "Imported/chats-and-tasks.md", Text: Export{Person: x.Person, ExportedAt: x.ExportedAt, Chats: x.Chats, Tasks: x.Tasks}.markdown()})
	}
	if len(x.Memory) > 0 {
		kept = append(kept, ExportNote{Path: "Imported/memory.md", Text: Export{Person: x.Person, ExportedAt: x.ExportedAt, Memory: x.Memory}.markdown()})
	}
	more, err := e.importNotes(person, "", by, kept)
	rep.Notes += more.Notes
	rep.Skipped += more.Skipped
	rep.Renamed += more.Renamed
	rep.LeftOut = append(rep.LeftOut, more.LeftOut...)
	if err != nil {
		return rep, err
	}
	rep.Skills, more.LeftOut = e.importSkills(person, x.Skills)
	rep.LeftOut = append(rep.LeftOut, more.LeftOut...)
	return rep, nil
}

// vaultNotes reads a zip of markdown notes — a Hermes/Obsidian vault as
// exported — skipping hidden folders (.obsidian, .trash) and anything
// that is not a note.
func vaultNotes(b []byte) ([]ExportNote, error) {
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		return nil, errors.New("that is not a zip of notes, a Zmora export, or markdown")
	}
	var out []ExportNote
	total := 0
	for _, f := range z.File {
		if f.FileInfo().IsDir() || !strings.HasSuffix(strings.ToLower(f.Name), ".md") {
			continue
		}
		if cleanNotePath(f.Name) == "" || slices.Contains(strings.Split(strings.ReplaceAll(f.Name, "\\", "/"), "/"), "..") {
			continue // a path that tries to leave the vault is not a note in it
		}
		if len(out) >= importNotesMost || total > importBytesMost {
			break
		}
		rc, err := f.Open()
		if err != nil {
			continue
		}
		text, err := io.ReadAll(io.LimitReader(rc, (1<<20)+1))
		rc.Close()
		if err != nil || len(text) > 1<<20 {
			continue
		}
		total += len(text)
		out = append(out, ExportNote{Path: f.Name, Text: string(text)})
	}
	if len(out) == 0 {
		return nil, errors.New("no markdown notes in that zip")
	}
	return out, nil
}

// NotePage is one knowledge-base note, read by its person.
type NotePage struct {
	Shell
	NotePath string
	Text     string
	Profile  string
}

// DataPage is /data: export and import.
type DataPage struct {
	Shell
	Report *ImportReport
}

func (s *web) platformRoutes() {
	s.mux.HandleFunc("GET /search", func(w http.ResponseWriter, r *http.Request) {
		sc := s.scope(r)
		q := strings.TrimSpace(r.URL.Query().Get("q"))
		hits := s.e.globalSearch(sc, q, 100)
		if r.URL.Query().Get("format") == "json" {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]any{"query": q, "hits": hits})
			return
		}
		p := SearchPage{Shell: s.shell(sc, "Search"), Query: q, Hits: hits, Counts: map[string]int{}}
		for _, h := range hits {
			p.Counts[h.Kind]++
		}
		put(w, 200, p)
	})
	s.mux.HandleFunc("GET /note", func(w http.ResponseWriter, r *http.Request) {
		sc := s.scope(r)
		profile := cmp.Or(r.URL.Query().Get("profile"), sc.me.Name)
		if !(scope{me: sc.me}).sees(profile) {
			s.message(w, r, 404, "Not found", "There is no such note.")
			return
		}
		n, err := s.e.kbNotes(profile, false)
		if err != nil {
			s.message(w, r, 404, "Not found", "There is no such note.")
			return
		}
		defer n.Close()
		note, err := n.Read(r.URL.Query().Get("path"))
		if err != nil {
			s.message(w, r, 404, "Not found", "There is no such note.")
			return
		}
		put(w, 200, NotePage{Shell: s.shell(sc, note.Path), NotePath: note.Path, Text: note.Text, Profile: profile})
	})
	s.get("/data", func(r *http.Request, sc scope) any {
		return DataPage{Shell: s.shell(sc, "Your data")}
	})
	s.mux.HandleFunc("GET /export", func(w http.ResponseWriter, r *http.Request) {
		sc := s.scope(r)
		person := cmp.Or(r.URL.Query().Get("profile"), sc.who())
		if !(scope{me: sc.me}).sees(person) || person == "" {
			s.message(w, r, 404, "Not found", "There is nobody by that name here.")
			return
		}
		x := s.e.exportOf(person)
		day := time.Now().UTC().Format("2006-01-02")
		if r.URL.Query().Get("format") == "md" {
			w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
			w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", "zmora-"+person+"-"+day+".md"))
			io.WriteString(w, x.markdown())
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", "zmora-"+person+"-"+day+".json"))
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		enc.Encode(x)
	})
	s.mux.HandleFunc("POST /import", func(w http.ResponseWriter, r *http.Request) {
		sc := s.scope(r)
		r.Body = http.MaxBytesReader(w, r.Body, (importBytesMost)+(4<<20))
		if err := r.ParseMultipartForm(4 << 20); err != nil && r.PostForm == nil {
			if err := r.ParseForm(); err != nil {
				s.message(w, r, 400, "Not imported", "That upload could not be read.")
				return
			}
		}
		person := cmp.Or(r.PostForm.Get("profile"), sc.me.Name)
		if !(scope{me: sc.me}).sees(person) || person == "" {
			s.message(w, r, 404, "Not imported", "There is nobody by that name here.")
			return
		}
		var b []byte
		name := strings.TrimSpace(r.PostForm.Get("name"))
		if f, head, err := r.FormFile("file"); err == nil {
			defer f.Close()
			b, err = io.ReadAll(io.LimitReader(f, importBytesMost+1))
			if err != nil || len(b) > importBytesMost {
				s.message(w, r, 409, "Not imported", "That file is too large to import here.")
				return
			}
			name = cmp.Or(name, head.Filename)
		} else if text := r.PostForm.Get("text"); strings.TrimSpace(text) != "" {
			b = []byte(text)
			name = cmp.Or(name, "pasted-note.md")
		} else {
			s.message(w, r, 409, "Not imported", "Choose a file, or paste the text.")
			return
		}
		rep, err := s.e.importAny(person, sc.me.Name, name, b)
		if err != nil {
			s.message(w, r, 409, "Not imported", err.Error())
			return
		}
		s.e.noteChange(sc.me.Name, "imported %d notes and %d skills for %s (%d already there, %d kept beside a different note)",
			rep.Notes, rep.Skills, person, rep.Skipped, rep.Renamed)
		put(w, 200, DataPage{Shell: s.shell(sc, "Your data"), Report: &rep})
	})
}

// importAny works out what was handed in: a Zmora export, a zip of vault
// notes, or one markdown note.
func (e *Engine) importAny(person, by, name string, b []byte) (ImportReport, error) {
	trimmed := bytes.TrimSpace(b)
	if len(trimmed) > 0 && trimmed[0] == '{' {
		var x Export
		if err := json.Unmarshal(trimmed, &x); err == nil && strings.HasPrefix(x.Format, "zmora-export/") {
			return e.importExport(person, by, x)
		}
		return ImportReport{}, errors.New("that JSON is not a Zmora export")
	}
	if len(b) > 4 && b[0] == 'P' && b[1] == 'K' {
		notes, err := vaultNotes(b)
		if err != nil {
			return ImportReport{}, err
		}
		return e.importNotes(person, "Imported", by, notes)
	}
	if !utf8.Valid(b) {
		return ImportReport{}, errors.New("that is not text, a zip of notes, or a Zmora export")
	}
	return e.importNotes(person, "Imported", by, []ExportNote{{Path: cmp.Or(name, "note.md"), Text: string(b)}})
}
