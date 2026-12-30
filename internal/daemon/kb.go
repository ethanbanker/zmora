package daemon

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"zmora/internal/core"
	"zmora/internal/memory"
)

// The knowledge base is a person's notes folder. note_* tools reach it only
// through a brief's grant, which an agent seat never gets; kb_* is the
// seat's way in, and the owner's self-maintenance path: any seat with
// memory may read, only a trusted task (the owner's, or their full-access
// seat's, re-checked at call time) may write, update or archive. Every
// path is jailed to the folder by memory.Notes, private folders stay out,
// writes land in the changelog and the log, and nothing is ever deleted:
// archiving moves a note under Archive/.

const (
	kbStaleAfter = 90 * 24 * time.Hour // untouched this long: flagged in listings
	kbScanNotes  = 200                 // notes read for stale claims in one look
	kbScanBytes  = 256 << 10           // bigger notes are not scanned for claims
	kbDiffCap    = 4000                // diff carried on the record and shown back
	kbArchiveDir = "Archive"
)

// kbFor opens the person's knowledge base for a task. write asks for the
// writing grant; it is refused unless the task is trusted right now, so a
// plain seat reads and a revoked full seat stops writing at once.
func (e *Engine) kbFor(t core.Task, write bool) (*memory.Notes, error) {
	if t.Spec.Private() {
		return nil, errors.New("the agent that started this has no access to the knowledge base")
	}
	p, _ := e.cfg.Settings.Config().Person(t.Profile)
	if p.Notes == nil || p.Notes.Folder == "" {
		return nil, errors.New("no knowledge base is set up for " + t.Profile)
	}
	except := slices.Clone(p.Notes.Private)
	notes, skills := RealPath(p.Notes.Folder), RealPath(e.skillsDir())
	if core.Within(notes, []string{skills}) {
		return nil, errors.New("the knowledge base folder is inside the skills folder, which tasks cannot use")
	}
	if rel, err := relPath(notes, skills); err == nil && rel != "" {
		except = append(except, rel)
	}
	sc := memory.NoteScope{Root: p.Notes.Folder, Include: []string{"."}, Exclude: except, Changelog: p.Notes.Changelog}
	if write {
		if !e.trustedNow(t) {
			return nil, errors.New("only an owner's task or a full-access seat can change the knowledge base; this one may read it")
		}
		sc.Write = []string{"."}
		if sc.Changelog == "" {
			// No changelog was ever set, so every write refused and the
			// agent had no way to set the field: stale notes could not
			// self-fix. A trusted write fills in the sensible default,
			// persists it, and audits it; the changelog note itself is
			// created by the first write that needs it.
			sc.Changelog = defaultChangelog(except)
			if set, err := e.cfg.Settings.SetNotesChangelog(t.Profile, sc.Changelog); err == nil && set {
				e.noteChange(t.Profile, "the agent in task %s set the knowledge base changelog to %s (none was set, so kb writes could not record themselves)", t.ID, sc.Changelog)
			}
		}
	}
	return memory.OpenNotes(sc)
}

// relPath is filepath.Rel without importing it twice over: the part of
// skills inside notes, or "" when it is not inside.
func relPath(notes, skills string) (string, error) {
	rest, ok := strings.CutPrefix(skills, notes+"/")
	if !ok {
		return "", errors.New("not inside")
	}
	if strings.HasPrefix(rest, ".") || strings.Contains(rest, "/.") {
		return "", errors.New("hidden, out of reach anyway")
	}
	return rest, nil
}

// kbStale is one note the platform disagrees with, or nobody has touched.
type kbStale struct {
	Path    string   `json:"path"`
	Claims  []string `json:"claims,omitempty"` // Zmora versions it claims that are not this one
	Version string   `json:"version,omitempty"`
	AgeDays int      `json:"age_days"`
}

func (s kbStale) why() string {
	var parts []string
	if len(s.Claims) > 0 {
		parts = append(parts, fmt.Sprintf("claims Zmora %s, this is %s", strings.Join(s.Claims, ", "), s.Version))
	}
	if time.Duration(s.AgeDays)*24*time.Hour > kbStaleAfter {
		parts = append(parts, fmt.Sprintf("untouched %d days", s.AgeDays))
	}
	return strings.Join(parts, "; ")
}

var versionClaim = regexp.MustCompile(`(?i)\b(?:v|version\s+)(\d+\.\d+\.\d+)\b`)

// kbStaleNotes flags notes claiming a Zmora version that is not the running
// one (a seeded note saying v0.2.8 under v0.2.14 is wrong wherever it is
// read from) and notes untouched past kbStaleAfter. It reads at most
// kbScanNotes notes; a folder that cannot be read flags nothing here (the
// heartbeat already says the folder itself is gone).
func (e *Engine) kbStaleNotes(profile string, now time.Time) []kbStale {
	p, ok := e.cfg.Settings.Config().Person(profile)
	if !ok || p.Notes == nil || p.Notes.Folder == "" {
		return nil
	}
	n, err := memory.OpenNotes(memory.NoteScope{Root: p.Notes.Folder, Include: []string{"."},
		Exclude: slices.Clone(p.Notes.Private), Changelog: p.Notes.Changelog})
	if err != nil {
		return nil
	}
	defer n.Close()
	entries, err := n.Entries()
	if err != nil {
		return nil
	}
	current := strings.TrimPrefix(e.cfg.Build.Version, "v")
	var out []kbStale
	read := 0
	for _, en := range entries {
		s := kbStale{Path: en.Path, AgeDays: int(now.Sub(en.Changed).Hours() / 24)}
		if current != "" && current != "dev" && en.Size <= kbScanBytes && read < kbScanNotes {
			read++
			// Cached by fingerprint: platform and heartbeat ask often,
			// and the notes may live on a slow mount.
			key := fmt.Sprintf("%s|%s|%d|%d|%s", profile, en.Path, en.Changed.UnixNano(), en.Size, current)
			e.kbMu.Lock()
			claims, cached := e.kbClaims[key]
			e.kbMu.Unlock()
			if !cached {
				if note, err := n.Read(en.Path); err == nil && strings.Contains(strings.ToLower(note.Text), "zmora") {
					for _, m := range versionClaim.FindAllStringSubmatch(note.Text, -1) {
						if m[1] != current && !slices.Contains(claims, "v"+m[1]) {
							claims = append(claims, "v"+m[1])
						}
					}
				}
				e.kbMu.Lock()
				if e.kbClaims == nil || len(e.kbClaims) > 4096 {
					e.kbClaims = map[string][]string{}
				}
				e.kbClaims[key] = claims
				e.kbMu.Unlock()
			}
			s.Claims = claims
			if len(s.Claims) > 0 {
				s.Version = "v" + current
			}
		}
		if s.why() != "" {
			out = append(out, s)
		}
	}
	slices.SortFunc(out, func(a, b kbStale) int {
		if (len(a.Claims) > 0) != (len(b.Claims) > 0) {
			if len(a.Claims) > 0 {
				return -1 // wrong before merely old
			}
			return 1
		}
		return strings.Compare(a.Path, b.Path)
	})
	return out
}

// kbTool runs one kb_* call. in carries path/text/hash/what/why as sent.
func (e *Engine) kbTool(t core.Task, tool string, in kbIn) (string, error) {
	write := tool != "kb_list" && tool != "kb_read" && tool != "kb_search"
	n, err := e.kbFor(t, write)
	if err != nil {
		return "", err
	}
	defer n.Close()
	g := memory.Grant{Profile: t.Profile}
	by := "task " + t.ID
	if t.Spec.Agent != nil {
		by = "agent task " + t.ID
	}
	record := func(ev core.Event, err error) error {
		if ev.Type != "" {
			err = errors.Join(err, e.record(func() ([]core.Event, error) { return one(ev, nil) }))
		}
		return err
	}
	switch tool {
	case "kb_list":
		entries, err := n.Entries()
		if err != nil {
			return "", err
		}
		stale := map[string]kbStale{}
		for _, s := range e.kbStaleNotes(t.Profile, time.Now()) {
			stale[s.Path] = s
		}
		var lines []string
		for _, en := range entries {
			line := en.Path
			if s, ok := stale[en.Path]; ok {
				line += " [stale: " + s.why() + "]"
			}
			lines = append(lines, line)
		}
		if len(lines) > 500 {
			lines = append(lines[:500], fmt.Sprintf("and %d more", len(lines)-500))
		}
		if len(lines) == 0 {
			return "the knowledge base has no notes yet; kb_write keeps the first one", nil
		}
		return strings.Join(lines, "\n"), nil
	case "kb_search":
		found, err := n.Search(in.Query, memory.MaxPassages)
		if err != nil {
			return "", err
		}
		return found.String(), nil
	case "kb_read":
		x, err := n.Read(in.Path)
		if err != nil {
			return "", err
		}
		return "hash: " + x.Hash + "\n\n" + x.Text, nil
	case "kb_write":
		if x, err := n.Read(in.Path); err == nil {
			if x.Text == in.Text {
				return "the note has exactly this text", nil
			}
			return "", fmt.Errorf("%s already exists; kb_read it and kb_update with its hash, so nothing is overwritten unseen", in.Path)
		}
		ev, err := n.Write(g, in.Path, in.Text, "", by, in.What, time.Now())
		if err := record(ev, err); err != nil {
			return "", err
		}
		e.noteChange(t.Profile, "the agent in task %s wrote knowledge base note %s: %s", t.ID, in.Path, short(in.What, 200))
		return "written, and added to the changelog", nil
	case "kb_update":
		old, err := n.Read(in.Path)
		if err != nil {
			return "", err
		}
		if old.Text == in.Text {
			return "the note has exactly this text", nil
		}
		diff := kbDiff(old.Text, in.Text)
		ev, err := n.WriteDiff(g, in.Path, in.Text, in.Hash, by, in.What, capLines(diff, kbDiffCap), time.Now())
		if err := record(ev, err); err != nil {
			return "", err
		}
		e.noteChange(t.Profile, "the agent in task %s updated knowledge base note %s: %s", t.ID, in.Path, short(in.What, 200))
		return "updated, and added to the changelog. What changed:\n" + capLines(diff, kbDiffCap), nil
	case "kb_archive":
		if strings.HasPrefix(strings.ToLower(in.Path), strings.ToLower(kbArchiveDir)+"/") {
			return "", fmt.Errorf("%s is already archived", in.Path)
		}
		to := kbArchiveDir + "/" + in.Path
		ev, err := n.Move(g, in.Path, to, by, in.Why, time.Now())
		if err := record(ev, err); err != nil {
			return "", err
		}
		e.noteChange(t.Profile, "the agent in task %s archived knowledge base note %s to %s: %s", t.ID, in.Path, to, short(in.Why, 200))
		return "archived to " + to + ", and added to the changelog; nothing was deleted", nil
	}
	return "", errors.New("unknown tool " + tool)
}

type kbIn struct{ Path, Text, Hash, What, Why, Query string }

// kbDiff is a plain line diff, capped: past a size where the exact one gets
// slow it shows everything as replaced.
func kbDiff(a, b string) string {
	x := strings.Split(strings.TrimSuffix(a, "\n"), "\n")
	y := strings.Split(strings.TrimSuffix(b, "\n"), "\n")
	var out strings.Builder
	put := func(mark, l string) { out.WriteString(mark + l + "\n") }
	if len(x)*len(y) > 1<<20 {
		for _, l := range x {
			put("-", l)
		}
		for _, l := range y {
			put("+", l)
		}
		return out.String()
	}
	common := make([][]int32, len(x)+1)
	for i := range common {
		common[i] = make([]int32, len(y)+1)
	}
	for i := len(x) - 1; i >= 0; i-- {
		for j := len(y) - 1; j >= 0; j-- {
			if x[i] == y[j] {
				common[i][j] = common[i+1][j+1] + 1
			} else {
				common[i][j] = max(common[i+1][j], common[i][j+1])
			}
		}
	}
	for i, j := 0, 0; i < len(x) || j < len(y); {
		switch {
		case i < len(x) && j < len(y) && x[i] == y[j]:
			i, j = i+1, j+1 // unchanged lines are not shown
		case i < len(x) && (j == len(y) || common[i+1][j] >= common[i][j+1]):
			put("-", x[i])
			i++
		default:
			put("+", y[j])
			j++
		}
	}
	return out.String()
}

// capLines cuts text at a byte cap on a line boundary, saying so.
func capLines(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := strings.LastIndex(s[:n], "\n")
	if cut < 0 {
		cut = n
	}
	return s[:cut] + "\n... (diff cut here; the note itself is whole)\n"
}

// defaultChangelog is the changelog note a knowledge base gets when none
// was set: the obvious name, unless a private folder already claims it.
func defaultChangelog(except []string) string {
	for _, name := range []string{"Changelog.md", "Zmora Changelog.md", "Knowledge Base Changelog.md"} {
		if !private(name, except) {
			return name
		}
	}
	return "Changelog.md"
}

// kbChangeView is one knowledge-base change as observability and the
// platform tool show it: the audit trail of kb_write/kb_update/kb_archive
// (and note_write), which until now lived only in the changelog note and
// an event nothing rendered. The diff is capped; the log has it whole.
type kbChangeView struct {
	TS      string `json:"ts"`
	Person  string `json:"person"`
	Path    string `json:"path"`
	What    string `json:"what"`
	By      string `json:"by"`
	MovedTo string `json:"moved_to,omitempty"`
	Diff    string `json:"diff,omitempty"`
}

// kbChanges lists the newest knowledge-base changes, one person's or
// everyone's for "". Reading the log each time is the price of showing
// the record itself rather than a copy that can drift.
func (e *Engine) kbChanges(person string, most int) []kbChangeView {
	if e.store == nil {
		return nil
	}
	evs, err := e.store.OfType(memory.EvNoteWritten)
	if err != nil {
		return nil
	}
	var out []kbChangeView
	for i := len(evs) - 1; i >= 0 && len(out) < most; i-- {
		ev := evs[i]
		if person != "" && ev.Profile != person {
			continue
		}
		var p memory.NoteWritten
		if err := json.Unmarshal(ev.Payload, &p); err != nil {
			continue
		}
		out = append(out, kbChangeView{TS: ev.TS, Person: ev.Profile, Path: p.Path,
			What: p.What, By: p.By, MovedTo: p.MovedTo, Diff: capLines(p.Diff, 1000)})
	}
	return out
}
