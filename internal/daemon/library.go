package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"zmora/internal/core"
	"zmora/internal/memory"
	"zmora/internal/model"
	"zmora/internal/skill"
)

// Skills, memory and notes. What there is comes from the log: the skill library
// and what was learned are folds of it, the memory index is a file made from it.

const indexFile = "memory.db"

// openIndex opens the memory index, or starts it again if it cannot be used.
func (e *Engine) openIndex(again bool) error {
	path := filepath.Join(e.cfg.DataDir, indexFile)
	drop := func() {
		for _, s := range []string{"", "-wal", "-shm"} {
			os.Remove(path + s)
		}
	}
	if again {
		if e.memory != nil {
			e.memory.Close()
		}
		drop()
	}
	var err error
	if e.memory, err = memory.Open(path); err != nil {
		// Its vectors are not in the log, so the file is kept.
		aside := path + "-aside-" + time.Now().Format("20060102-150405")
		for _, s := range []string{"", "-wal", "-shm"} {
			if err := os.Rename(path+s, aside+s); err != nil && !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("the memory index cannot be used, nor moved aside to make it again: %w", err)
			}
		}
		e.IndexAside = fmt.Sprintf("%v; it was moved to %s and is made again from the log", err, aside)
		e.memory, err = memory.Open(path)
	}
	return err
}

// restoreLibrary brings the library, the index and the episodes up to the log.
func (e *Engine) restoreLibrary() error {
	if e.unfolded != nil || e.memory.Seq() > e.seq.Load() {
		// The index is of another log, such as before a restored backup.
		if err := e.openIndex(true); err != nil {
			return err
		}
		evs, err := e.store.Events("", 0, 0)
		if err != nil {
			return err
		}
		for _, ev := range evs {
			if err := e.memory.Apply(ev); err != nil {
				return err
			}
		}
		e.unfolded = nil
	}
	for _, t := range e.Tasks() {
		e.mu.Lock()
		err := e.retain(t)
		e.mu.Unlock()
		if err != nil {
			return err
		}
	}
	return nil
}

// fold gives an event that is in the log to the library and the index. Needs mu.
func (e *Engine) fold(ev core.Event) {
	apply := func(ev core.Event) {
		if err := e.learned.Apply(ev); err != nil && e.libraryErr == nil {
			e.libraryErr = err
		}
	}
	// The brief says which skills went in, so one event records both.
	switch ev.Type {
	case core.EvTaskCreated:
		var sp core.Spec
		json.Unmarshal(ev.Payload, &sp)
		apply(ev)
		if len(sp.SkillPins) > 0 {
			apply(attached(ev, sp.SkillPins))
		}
	case core.EvTaskCompacted:
		var p core.Compacted
		json.Unmarshal(ev.Payload, &p)
		if len(p.Task.Spec.SkillPins) > 0 {
			apply(attached(ev, p.Task.Spec.SkillPins))
		}
		for _, pin := range p.Reused {
			// Skills it read for itself: the tally survives compaction.
			rev := ev
			rev.Type = skill.EvReused
			rev.TaskID = ""
			rev.Payload, _ = json.Marshal(skill.Reused{Task: ev.TaskID, Pin: skill.Pin{Name: pin.Name, Version: pin.Version, Hash: pin.Hash}, How: "skill_list"})
			apply(rev)
		}
		apply(ev)
	default:
		apply(ev)
	}
	if err := e.memory.Apply(ev); err != nil && e.unfolded == nil {
		e.unfolded = err // the next start makes it again
	}
}

func attached(ev core.Event, pins []core.SkillPin) core.Event {
	ev.Type = skill.EvAttached
	ev.Payload, _ = json.Marshal(map[string]any{"skills": pins})
	return ev
}

// record appends events of the library. make sees the state they will be applied
// to: nothing else is logged in between.
func (e *Engine) record(make func() ([]core.Event, error)) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	evs, refused := make()
	for _, ev := range evs { // a refusal can be worth a record too
		if ev.TS == "" {
			ev.TS = now()
		}
		ev.TaskID = "" // these change no task
		if err := e.append(ev); err != nil {
			return err
		}
	}
	return refused
}

func one(ev core.Event, err error) ([]core.Event, error) {
	if ev.Type == "" {
		return nil, err
	}
	return []core.Event{ev}, err
}

// retain remembers how a task ended. Needs mu.
func (e *Engine) retain(t core.Task) error {
	ep, ok := memory.EpisodeOf(t)
	if !ok || e.unfolded != nil || t.Spec.Private() || t.Spec.Outside() {
		return nil // what somebody from outside wrote does not become what is known here
	}
	var ev core.Event
	err := e.memory.Read(func(s *memory.State) (err error) {
		ev, err = s.Retain(memory.Grant{Profile: t.Profile}, ep)
		return err
	})
	if err == nil {
		ev.TS = t.UpdatedAt
		if err := e.append(ev); err != nil {
			return err
		}
	}
	// Raw truth beside the episode: verbatim chunks, speaker/status labelled,
	// indexed as-is so recall can show the words themselves.
	for _, c := range memory.ChunksOf(t) {
		var cev core.Event
		err := e.memory.Read(func(s *memory.State) (err error) {
			cev, err = s.RetainChunk(memory.Grant{Profile: t.Profile}, c)
			return err
		})
		if err != nil {
			continue // known already
		}
		cev.TS = t.UpdatedAt
		if err := e.append(cev); err != nil {
			return err
		}
	}
	return nil
}

// Skills on disk.

// PeopleSkills is the folder of the skills folder that has one folder a person.
const PeopleSkills = "people"

func (e *Engine) skillsDir() string {
	if d := e.cfg.Settings.Config().SkillsDir; d != "" {
		return d
	}
	return filepath.Join(e.cfg.DataDir, "skills")
}

// syncSkills takes in what is new in the skills folder.
func (e *Engine) syncSkills() error {
	dir := e.skillsDir()
	files, bad := skill.Scan(dir)
	// people/NAME holds the skills of one person; the rest are everybody's.
	whose := map[string][]skill.File{}
	cfg := e.cfg.Settings.Config()
	for _, f := range files {
		rest, ok := strings.CutPrefix(f.Path, PeopleSkills+"/")
		name, _, _ := strings.Cut(rest, "/")
		if _, known := cfg.Person(name); !ok {
			whose[skill.Shared] = append(whose[skill.Shared], f)
		} else if known && name != "" {
			whose[name] = append(whose[name], f)
		} else {
			bad = append(bad, skill.Problem{Path: f.Path, Why: "there is nobody called " + name + " here"})
		}
	}
	err := e.record(func() ([]core.Event, error) {
		var all []core.Event
		for _, profile := range slices.Sorted(maps.Keys(whose)) { // each has its own names
			evs, worse := e.learned.Skills().Sync(profile, whose[profile])
			bad = append(bad, worse...)
			all = append(all, evs...)
		}
		return all, nil
	})
	if err != nil {
		return err
	}
	for i := range bad {
		if rel, err := filepath.Rel(dir, bad[i].Path); err == nil && filepath.IsAbs(bad[i].Path) {
			bad[i].Path = rel
		}
	}
	e.mu.Lock()
	e.skillProblems = bad
	e.mu.Unlock()
	return nil
}

// equip settles what a brief gets besides its own words: the exact versions of
// its skills, and which notes and folder it has. It never adds a capability.
func (e *Engine) equip(profile string, sp *core.Spec) (bad []string) {
	sp.SkillPins, sp.AutoSkills, sp.AutoNearMiss, sp.EvidenceFields, sp.Folder, sp.Remembered, sp.Noted, sp.ProjectSays = nil, nil, nil, nil, "", e.remind(profile, *sp), "", ""
	person, known := e.cfg.Settings.Config().Person(profile)
	if known {
		sp.Folder = person.Folder()
	}
	if sp.Project != "" {
		if bad = e.intoProject(person, sp); len(bad) > 0 {
			return bad
		}
	} else if sp.Agent != nil {
		sp.Folder = path.Join(sp.Folder, sp.Agent.Folder)
	}
	if sp.Agent != nil && !sp.Agent.Memory && len(sp.Notes)+len(sp.NotesWrite) > 0 {
		// A seat without memory cannot use anybody's notes, but that is
		// an optional capability: drop it visibly, never refuse the task
		// whole (a chat turn carries notes by default). applySeat and
		// startByKey already intersect; this catches a helper that
		// inherited its parent's agent stamp and notes together.
		sp.Notes, sp.NotesWrite = nil, nil
		note := "notes: an agent without memory cannot use anybody's notes"
		if !slices.Contains(sp.Dropped, note) {
			sp.Dropped = append(sp.Dropped, note)
			sp.Brief += "\n\n(Note from the harness: " + note +
				" — dropped. Do the rest without it, and say so if it mattered.)"
		}
	}
	if len(sp.Notes) > 0 {
		if person.Notes == nil {
			bad = append(bad, "notes: no notes folder is set up for "+profile)
		} else {
			for _, p := range sp.Notes {
				if private(p, person.Notes.Private) {
					bad = append(bad, "notes: "+p+" is private")
				}
			}
		}
		if len(bad) == 0 {
			sp.Noted = e.noted(profile, *sp)
		}
	}
	if sp.AnswerOnly {
		// The brief is the whole input: no memory is recalled into it
		// and no skill is auto-attached (a skill's evidence fields
		// would break the summary-only completion it exists for).
		sp.Remembered = ""
	}
	auto := false
	if len(sp.Skills) == 0 && len(bad) == 0 && !sp.AnswerOnly {
		// Nobody named a skill: attach what the goal is about, if the
		// catalogue has it. A match that does not fit is dropped below,
		// never a reason to refuse the task.
		refs, why, near := e.autoAttach(profile, *sp)
		sp.AutoNearMiss = near // tuning evidence, attached or not
		if len(refs) > 0 {
			sp.Skills, sp.AutoSkills, auto = refs, why, true
		}
	}
	if len(sp.Skills) == 0 {
		return bad
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	lib := e.learned.Skills()
	for i, ref := range sp.Skills {
		if !strings.Contains(ref, "@") {
			cur, ok := lib.Current(profile, ref)
			if !ok {
				bad = append(bad, "skills: there is no "+ref)
				continue
			}
			sp.Skills[i] = cur.Ref()
		}
	}
	if len(bad) > 0 {
		return bad
	}
	want := lib.EvidenceFor(profile, sp.Skills)
	_, ev, refused := lib.Attach("t_0", skill.Brief{Profile: profile, Spec: *sp, Evidence: want}, sp.Skills)
	for _, r := range refused {
		bad = append(bad, "skills: "+r)
	}
	if len(bad) > 0 {
		return bad
	}
	var at struct{ Skills []core.SkillPin }
	if err := json.Unmarshal(ev.Payload, &at); err != nil {
		return []string{"skills: " + err.Error()}
	}
	size := 0
	for _, p := range at.Skills {
		size += p.Tokens
	}
	if size > sp.Budget.MaxTokens/2 {
		if auto {
			// Unprompted instructions do not get to crowd out the work:
			// keep the best match if it fits alone, else none.
			for len(at.Skills) > 0 && size > sp.Budget.MaxTokens/2 {
				size -= at.Skills[len(at.Skills)-1].Tokens
				at.Skills = at.Skills[:len(at.Skills)-1]
				sp.Skills = sp.Skills[:len(sp.Skills)-1]
				sp.AutoSkills = sp.AutoSkills[:len(sp.AutoSkills)-1]
			}
			if len(at.Skills) == 0 {
				sp.Skills, sp.AutoSkills = nil, nil
				return nil
			}
		} else {
			return []string{fmt.Sprintf("skills: about %d tokens of instructions would take over half of max_tokens (%d)", size, sp.Budget.MaxTokens)}
		}
	}
	sp.SkillPins, sp.EvidenceFields = at.Skills, want
	return nil
}

// startsOn is the tier a new task runs on, and why. One that failed below, or that a
// person moved up, does not come back down: it was to have a better model or none.
func (e *Engine) startsOn(t core.Task) (tier, why string) {
	tier, why = core.TierFor(t)
	if up := e.cfg.Settings.Config().StandIn(t.Profile, tier); up != "" && t.Raise == "" && t.Spec.Failed == "" && t.Spec.Job == nil {
		return up, fmt.Sprintf("no model is set up for %s, which it was meant for: %s", tier, why)
	}
	// A budget too small for a paid call on its tier falls through
	// to the local (free) tier at dispatch, instead of blocking or
	// escalating to a dearer tier because of the cap. Not for work a
	// person moved up, or that already failed below: that was to have a
	// better model or none, and the budget block then says so plainly.
	if t.Raise == "" && t.Spec.Failed == "" && t.Spec.Job == nil {
		if down, reason := e.model.BudgetFallthrough(t, tier, e.store.Spent); down != "" {
			return down, reason + " (it was meant for " + tier + ": " + why + ")"
		}
	}
	return tier, why
}

func (e *Engine) reminds(tier string, sp core.Spec) bool {
	return sp.Job == nil && e.memory != nil && !sp.Private() && (tier != core.TierHelpers || has(sp.Capabilities, "memory"))
}

// remind looks up what memory has about a new task. One that starts on the helpers tier
// gets it too: it is not shown there, but the worker that takes over needs it.
func (e *Engine) remind(profile string, sp core.Spec) string {
	if sp.Job != nil || e.memory == nil || sp.Private() {
		return ""
	}
	hits, err := e.memory.Relevant(sp.Goal+"\n"+sp.Brief, memory.Grant{Profile: profile, ReadShared: true}, time.Now(), remindOf)
	if err != nil {
		return "" // it can still ask with recall, which says what is wrong
	}
	hits = slices.DeleteFunc(hits, func(h memory.Hit) bool {
		t, ok := e.Task(h.Task)
		return ok && h.Kind == memory.KindEpisode && t.Marked != nil && t.Marked.Mark == core.MarkWrong
	})
	for i := range hits {
		hits[i].Text, hits[i].Quote = short(hits[i].Text, 300), short(hits[i].Quote, 300)
	}
	return memory.ForBrief(hits)
}

// usualPrivate are the private note folders a person gets unless somebody says
// otherwise: the form suggests them, and a request that leaves them out gets them.
var usualPrivate = []string{"People", "Private", "Journal"}

// privateNow is what a notes form shows for a person: their private folders, or
// the usual ones if they have no notes yet.
func privateNow(c model.Config, name string) []string {
	if p, ok := c.Person(name); ok && p.Notes != nil {
		return p.Notes.Private
	}
	return usualPrivate
}

func private(p string, folders []string) bool {
	return slices.ContainsFunc(folders, func(f string) bool {
		return core.Within(strings.ToLower(p), []string{strings.ToLower(strings.Trim(f, "/"))})
	})
}

// given is what the prompt gets on top of the task.
func (e *Engine) given(t core.Task) (g core.Given, err error) {
	g.History = e.history(t)
	g.Zone = e.zoneOf(t.Profile)
	e.mu.Lock()
	defer e.mu.Unlock()
	if t.Tier != core.TierHelpers && !t.Spec.Private() { // there it costs more than it adds
		p, _ := e.cfg.Settings.Config().Person(t.Profile)
		g.Persona = p.Persona
	}
	lib := e.learned.Skills()
	if len(t.Spec.SkillPins) > 0 {
		if g.Skills, err = lib.Rendered(attached(core.Event{Profile: t.Profile, TaskID: t.ID}, t.Spec.SkillPins)); err != nil {
			return g, err
		}
	}
	// The catalogue goes to whoever can use it: a chat (which briefs helpers
	// and does work itself) and any tier that may delegate, not only the
	// orchestrator. A skill nobody is shown is a skill nobody reuses.
	if t.Spec.Chat || core.ToolProblem(t, "delegate") == "" {
		var b strings.Builder
		for _, x := range lib.List(t.Profile) {
			if !x.Current || x.Status != skill.Active {
				continue
			}
			fmt.Fprintf(&b, "- %s (%s, %s tier or above", x.Name, x.Kind, x.Tier)
			if len(x.Needs) > 0 {
				fmt.Fprintf(&b, ", needs %s", strings.Join(x.Needs, ", "))
			}
			fmt.Fprintf(&b, "): %s\n", short(x.Description, 100))
			// Capped at 2400, not 6000: the catalogue rides every
			// chat/worker call, and at 6000 chars it was ~1.5k
			// tokens of every trivial task (Dec 30 composition
			// measurement). Names + one line each is enough to
			// choose; skill_list reads one in full.
			if b.Len() > 2400 {
				b.WriteString("- and more, not listed here\n")
				break
			}
		}
		g.Catalogue = b.String()
	}
	return g, nil
}

// inside runs one of the harness's own tools. It can run a second time after a
// crash, and then finds its own work instead of doing it again.
func (e *Engine) inside(ctx context.Context, t core.Task, c core.Call) core.ToolFinished {
	fin := core.ToolFinished{CallID: c.CallID, State: "done"}
	out, err := e.insideTool(ctx, t, c)
	if err != nil {
		fin.State, fin.ExitCode, out = "failed", 1, err.Error()
		if errors.Is(err, memory.ErrOutside) {
			fin.Refused = []string{c.Tool + " " + err.Error()}
		}
	}
	fin.Output, fin.OutputSize = out, int64(len(out))
	fin.WaitedMS = e.cardWaited(c.CallID)
	e.cardMu.Lock()
	fin.Tools = e.added[c.CallID]
	delete(e.added, c.CallID)
	e.cardMu.Unlock()
	return fin
}

// idList is one id or several, as a model sends them: "f_x", "f_x, f_y" or
// ["f_x", "f_y"] all mean the same, and none of them is worth a retry.
type idList []string

func (l *idList) UnmarshalJSON(b []byte) error {
	var many []string
	if json.Unmarshal(b, &many) == nil {
		*l = many
		return nil
	}
	var one string
	if err := json.Unmarshal(b, &one); err != nil {
		return err
	}
	*l = strings.FieldsFunc(one, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' })
	return nil
}

func (e *Engine) insideTool(ctx context.Context, t core.Task, c core.Call) (string, error) {
	var in struct {
		Query, Claim, Source, Subject, Value string
		Quote, Status, Speaker               string
		Corrects                             idList
		IDs                                  idList
		ExpectedCount                        int `json:"expected_count"`
		ID, Reason                           string
		Task                                 string `json:"task"`
		Confidence                           float64
		Path, Text, Hash, What               string
		Time, Date, Repeat, Remove           string
		Name, Description, Body, Why         string
		Kind, Tier, Needs, Evidence, Tasks   string
		Tools, Code, Test, Permissions       string
		Version, Safe, Place                 string
		HTML, Data, Title                    string
		Count                                int
	}
	if err := json.Unmarshal(c.Input, &in); err != nil {
		return "", err
	}
	if core.IsHostTool(c.Tool) {
		return e.hostTool(ctx, t, c)
	}
	if c.Tool == core.ConnectAccount {
		return e.connectTool(ctx, t, c)
	}
	if core.IsPasskeyTool(c.Tool) {
		return e.passkeyTool(ctx, t, c)
	}
	if core.IsPIMTool(c.Tool) {
		// Its own input shape: subject here is a mail subject, not
		// remember's subject, and one struct cannot hold both.
		var pin pimIn
		if err := json.Unmarshal(c.Input, &pin); err != nil {
			return "", err
		}
		return e.pimTool(ctx, t, c.Tool, pin)
	}
	g := memory.Grant{Profile: t.Profile, ReadShared: true}
	switch c.Tool {
	case "platform":
		// The harness's own answer, not a fetch of its public address.
		b, err := json.MarshalIndent(e.platformState(ctx, t.Profile, nil), "", " ")
		return string(b), err
	case "task_timeline":
		target := t
		if in.Task != "" && in.Task != t.ID {
			kid, ok := e.Task(in.Task)
			if !ok || !e.descendants(t)[in.Task] {
				return "", errors.New("task_timeline reads this task or one of its helpers; that is neither")
			}
			target = kid
		}
		out, err := e.timelineOf(target)
		if err != nil {
			return "", errors.New("the steps could not be read")
		}
		b, err := json.MarshalIndent(out, "", " ")
		return string(b), err
	case "remind", "reminders":
		return e.remindTool(t, c, ReminderForm{Text: in.Text, Date: in.Date, Time: in.Time}, in.Repeat, in.Remove)
	case "notify_person":
		return e.notifyPersonTool(ctx, t, in.Text)
	case "image_search":
		return e.imageSearchTool(ctx, t, in.Query, in.Count, in.Safe)
	case "web_search":
		return e.webSearchTool(ctx, in.Query, in.Count)
	case "weather":
		return e.weatherTool(ctx, in.Place)
	case "tool_catalogue":
		return e.toolCatalogue(t, in.Query), nil
	case "skill_list":
		return e.skillList(t, in.Name)
	case "skill_write":
		return e.skillWriteTool(t, skillWrite{in.Name, in.Description, in.Body, in.Why, in.Kind, in.Tier, in.Needs, in.Evidence, in.Tasks})
	case "skill_revoke":
		return e.skillRevokeTool(t, in.Name, in.Why)
	case "kb_list", "kb_read", "kb_search", "kb_write", "kb_update", "kb_archive":
		return e.kbTool(t, c.Tool, kbIn{in.Path, in.Text, in.Hash, in.What, in.Why, in.Query})
	case "plugin_list":
		return e.pluginList(t, in.Name)
	case "plugin_write":
		return e.pluginWriteTool(ctx, t, c, pluginWrite{in.Name, in.Description, in.Tools, in.Code, in.Test, in.Why, in.Permissions})
	case "plugin_disable":
		return e.pluginDisableTool(t, in.Name, in.Version, in.Why)
	case "plugin_delete":
		return e.pluginDeleteTool(t, in.Name, in.Why)
	case "site_publish", "site_data", "site_list", "site_unpublish":
		return e.siteTool(t, c.Tool, in.Name, in.Title, in.HTML, in.Data)
	case "connector_list":
		return e.connectorListTool(t)
	case "connector_remove":
		return e.connectorRemoveTool(ctx, t, in.ID, in.Name, in.Why)
	case "recall":
		hits, err := e.search(ctx, t.Profile, in.Query, g, 8)
		if err == nil {
			hits = e.ownSavesFirst(t, g, in.Query, hits)
		}
		if err == nil && len(hits) == 0 {
			return "nothing about this is remembered", nil
		}
		if err != nil {
			return "", err
		}
		// Abstention: the closest record is not an answer when the
		// question's scope word is nowhere in it ("cabin wifi
		// password" must not answer with the home one).
		return memory.ForBriefChecked(hits, e.memory.Assess(in.Query, g, hits)), nil
	case "remember":
		// This task is a source too: what a person just said is kept now,
		// not after the task ends and an extractor maybe finds it.
		srcID := in.Source
		if srcID == "" {
			srcID = t.ID
		}
		if src, ok := e.Task(srcID); !ok || src.Profile != t.Profile {
			return "", errors.New("source must be a task of yours; leave it out for this task")
		}
		conf := in.Confidence
		switch {
		case conf == 0:
			conf = 0.8
		case conf > 1 && conf <= 100:
			conf /= 100 // a percent, as models send it
		}
		subject, value, status := strings.TrimSpace(in.Subject), strings.TrimSpace(in.Value), in.Status
		if len(in.Corrects) > 0 && status == "" {
			status = "corrected"
		}
		shared := false
		if len(in.Corrects) > 0 {
			// Correcting a shared fact as the owner replaces it for everyone;
			// the subject is the old fact's if none was given.
			e.memory.Read(func(s *memory.State) error {
				if r, ok := s.Get(g, in.Corrects[0]); ok {
					shared = r.Profile == memory.Shared && e.trustedNow(t)
					if subject == "" {
						subject = r.Subject
					}
				}
				return nil
			})
		}
		if (subject == "") != (value == "") {
			if subject != "" && len(in.Corrects) > 0 {
				value = short(in.Claim, 200)
			} else {
				// Half a pair used to be silently dropped, keeping only the
				// claim: the fact then could not be corrected or disputed by
				// subject, and nobody was told. Refuse, storing nothing, so
				// the caller can give both halves or neither.
				return "", errors.New("remember: subject and value go together; give both, or neither for a claim on its own. Nothing was stored")
			}
		}
		if shared {
			g.WriteShared = true
		}
		err := e.record(func() ([]core.Event, error) {
			var ev core.Event
			err := e.memory.Read(func(s *memory.State) (err error) {
				ev, err = s.Learn(g, memory.Fact{Claim: in.Claim, Subject: subject, Value: value, Task: srcID,
					Confidence: conf, Quote: in.Quote, Speaker: in.Speaker, Status: status,
					Corrects: []string(in.Corrects)}, shared)
				return err
			})
			return one(ev, err)
		})
		if err != nil && !errors.Is(err, memory.ErrKnown) {
			return "", err
		}
		// Say what stands now, with ids: remembered, superseded, or disputed.
		out := "remembered"
		if errors.Is(err, memory.ErrKnown) {
			out = "already remembered"
		}
		e.memory.Read(func(s *memory.State) error {
			var me *memory.Record
			var gone []string
			for _, r := range s.List(g) {
				if r.Kind == memory.KindFact && r.Text == in.Claim && slices.Contains(r.Tasks, srcID) && me == nil {
					r := r
					me = &r
				}
			}
			if me != nil {
				out += " " + me.ID
				for _, r := range s.List(g) {
					if r.Superseded == me.ID {
						gone = append(gone, r.ID)
					}
				}
				if len(gone) > 0 {
					out += "; superseded " + strings.Join(gone, ", ")
				}
				if len(me.Conflicts) > 0 {
					out += "; disputed by " + strings.Join(me.Conflicts, ", ")
				}
			} else {
				// Kept but suppressed through a retracted source: say so,
				// with the id to restore, instead of a bare "remembered".
				for _, r := range s.Retracted(g) {
					if r.Kind == memory.KindFact && r.Text == in.Claim && slices.Contains(r.Tasks, srcID) {
						out = fmt.Sprintf("kept as %s but suppressed: its source was retracted with %s, so recall will not answer from it; restore that to bring it back",
							r.ID, strings.Join(r.RetractedVia, ", "))
						break
					}
				}
			}
			return nil
		})
		return out, nil
	case "retract":
		if !e.trustedNow(t) {
			return "", errors.New("retract: only an owner's task or a full-access seat can take memory away")
		}
		reason := short(in.Reason, 500)
		g.WriteShared = true
		if len(in.IDs) > 0 || strings.TrimSpace(in.Query) != "" {
			// Bulk: explicit scope plus a confirmed expected count, checked
			// against what the scope matches inside the same lock that
			// records it. A mismatch retracts nothing.
			if strings.TrimSpace(in.ID) != "" {
				return "", errors.New("retract: give id for one record, or ids/query with expected_count for bulk, not both")
			}
			var ids []string
			before := 0
			err := e.record(func() ([]core.Event, error) {
				before = e.suppressedCount(g)
				var evs []core.Event
				err := e.memory.Read(func(s *memory.State) (err error) {
					evs, ids, err = s.RetractBulk(g, memory.BulkScope{
						Query: strings.TrimSpace(in.Query), IDs: []string(in.IDs)},
						in.ExpectedCount, "agent:task "+t.ID, reason)
					return err
				})
				if err != nil {
					return nil, err
				}
				return evs, nil
			})
			if err != nil {
				return "", err
			}
			e.noteChange(t.Profile, "the agent in task %s bulk-retracted %d memory records: %s", t.ID, len(ids), reason)
			return fmt.Sprintf("retracted %d records (%s); %d records suppressed in all, linked evidence included. Restore undoes any of them by id",
				len(ids), strings.Join(ids, ", "), e.suppressedCount(g)-before), nil
		}
		if strings.TrimSpace(in.ID) == "" {
			return "", errors.New("retract needs the id recall gave the record, or ids/query with expected_count for bulk")
		}
		err := e.record(func() ([]core.Event, error) {
			var ev core.Event
			err := e.memory.Read(func(s *memory.State) (err error) {
				ev, err = s.Retract(g, strings.TrimSpace(in.ID), "agent:task "+t.ID, reason)
				return err
			})
			return one(ev, err)
		})
		if err != nil {
			return "", err
		}
		e.noteChange(t.Profile, "the agent in task %s retracted memory %s: %s", t.ID, strings.TrimSpace(in.ID), reason)
		return "retracted " + strings.TrimSpace(in.ID) + " (its linked chunks are suppressed with it; restore undoes it)", nil
	case "restore":
		if !e.trustedNow(t) {
			return "", errors.New("restore: only an owner's task or a full-access seat can bring memory back")
		}
		if strings.TrimSpace(in.ID) == "" {
			return "", errors.New("restore needs the id of the retracted record")
		}
		reason := short(in.Reason, 500)
		g.WriteShared = true
		err := e.record(func() ([]core.Event, error) {
			var ev core.Event
			err := e.memory.Read(func(s *memory.State) (err error) {
				ev, err = s.Restore(g, strings.TrimSpace(in.ID), "agent:task "+t.ID, reason)
				return err
			})
			return one(ev, err)
		})
		if err != nil {
			return "", err
		}
		e.noteChange(t.Profile, "the agent in task %s restored memory %s: %s", t.ID, strings.TrimSpace(in.ID), reason)
		return "restored " + strings.TrimSpace(in.ID) + e.stillSuppressed(g, strings.TrimSpace(in.ID)), nil
	}

	n, err := e.notesFor(t)
	if err != nil {
		return "", err
	}
	defer n.Close()
	switch c.Tool {
	case "note_list":
		names, err := n.List()
		if len(names) > 500 {
			names = append(names[:500], fmt.Sprintf("and %d more", len(names)-500))
		}
		return strings.Join(names, "\n"), err
	case "note_read":
		x, err := n.Read(in.Path)
		if err != nil {
			return "", err
		}
		return "hash: " + x.Hash + "\n\n" + x.Text, nil
	case "note_search":
		f, err := n.Search(in.Query, memory.MaxPassages)
		return f.String(), err
	case "note_write":
		if x, err := n.Read(in.Path); err == nil && x.Text == in.Text {
			return "the note has exactly this text", nil
		}
		ev, err := n.Write(g, in.Path, in.Text, in.Hash, "task "+t.ID, in.What, time.Now())
		if ev.Type != "" {
			err = errors.Join(err, e.record(func() ([]core.Event, error) { return one(ev, nil) }))
		}
		if err != nil {
			return "", err
		}
		return "written, and added to the changelog", nil
	}
	return "", errors.New("unknown tool " + c.Tool)
}

// suppressedCount is how many records a grant reaches are out of memory.
func (e *Engine) suppressedCount(g memory.Grant) int {
	n := 0
	e.memory.Read(func(s *memory.State) error { n = len(s.Retracted(g)); return nil })
	return n
}

// stillSuppressed says, after a restore, whether the record is still held
// out by another retraction.
func (e *Engine) stillSuppressed(g memory.Grant, id string) string {
	out := ""
	e.memory.Read(func(s *memory.State) error {
		for _, r := range s.Retracted(g) {
			if r.ID == id && len(r.RetractedVia) > 0 {
				out = "; it is still suppressed with " + strings.Join(r.RetractedVia, ", ") + ", restore that too to bring it back"
			}
		}
		return nil
	})
	return out
}

// seatMemory is the grant and audit name for a full-access seat acting on
// memory. Plain seats, and a non-owner's full seat, are refused; revoking
// Full revokes it at once.
func (e *Engine) seatMemory(k APIKey, profile string) (memory.Grant, string, string, error) {
	if !e.fullSeat(k) {
		return memory.Grant{}, "", "", errFullOnly
	}
	if profile == "" {
		profile = k.Person
	}
	if people := e.cfg.Settings.Config().People; len(people) > 0 {
		if _, ok := e.cfg.Settings.Config().Person(profile); !ok {
			return memory.Grant{}, "", "", fmt.Errorf("there is nobody called %s here", profile)
		}
	}
	return memory.Grant{Profile: profile, ReadShared: true, WriteShared: true},
		profile, "agent:" + k.Name + " (full access for " + k.Person + ")", nil
}

// retractBySeat takes a record out of memory for an owner's full-access seat,
// audited in the log with the seat's name and the reason.
func (e *Engine) retractBySeat(k APIKey, id, profile, reason string) error {
	g, profile, by, err := e.seatMemory(k, profile)
	if err != nil {
		return err
	}
	reason = short(reason, 500)
	err = e.record(func() ([]core.Event, error) {
		var ev core.Event
		err := e.memory.Read(func(s *memory.State) (err error) {
			ev, err = s.Retract(g, strings.TrimSpace(id), by, reason)
			return err
		})
		return one(ev, err)
	})
	if err != nil {
		return err
	}
	e.noteChange(k.Person, "the agent %s retracted memory %s of %s: %s", k.Name, strings.TrimSpace(id), profile, reason)
	return nil
}

// restoreBySeat undoes a retraction for an owner's full-access seat, audited
// the same way.
func (e *Engine) restoreBySeat(k APIKey, id, profile, reason string) error {
	g, profile, by, err := e.seatMemory(k, profile)
	if err != nil {
		return err
	}
	reason = short(reason, 500)
	err = e.record(func() ([]core.Event, error) {
		var ev core.Event
		err := e.memory.Read(func(s *memory.State) (err error) {
			ev, err = s.Restore(g, strings.TrimSpace(id), by, reason)
			return err
		})
		return one(ev, err)
	})
	if err != nil {
		return err
	}
	e.noteChange(k.Person, "the agent %s restored memory %s of %s: %s", k.Name, strings.TrimSpace(id), profile, reason)
	return nil
}

// retractBulkBySeat is retractBySeat for a confirmed scope: the expected
// count is checked against what the scope matches under the recording lock,
// and a mismatch retracts nothing. It returns the records named and how many
// were suppressed in all, linked evidence included.
func (e *Engine) retractBulkBySeat(k APIKey, sc memory.BulkScope, expected int, profile, reason string) ([]string, int, error) {
	g, profile, by, err := e.seatMemory(k, profile)
	if err != nil {
		return nil, 0, err
	}
	reason = short(reason, 500)
	before := 0
	var ids []string
	err = e.record(func() ([]core.Event, error) {
		before = e.suppressedCount(g)
		var evs []core.Event
		err := e.memory.Read(func(s *memory.State) (err error) {
			evs, ids, err = s.RetractBulk(g, sc, expected, by, reason)
			return err
		})
		if err != nil {
			return nil, err
		}
		return evs, nil
	})
	if err != nil {
		return nil, 0, err
	}
	e.noteChange(k.Person, "the agent %s bulk-retracted %d memory records of %s: %s", k.Name, len(ids), profile, reason)
	return ids, e.suppressedCount(g) - before, nil
}

// RealPath follows links as far as the path exists, so two names of one folder
// compare as equal.
func RealPath(p string) string {
	p = filepath.Clean(p)
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return real
	}
	if up := filepath.Dir(p); up != p {
		return filepath.Join(RealPath(up), filepath.Base(p))
	}
	return p
}

func (e *Engine) notesFor(t core.Task) (*memory.Notes, error) {
	p, _ := e.cfg.Settings.Config().Person(t.Profile) // as it is now: a folder made private counts at once
	if p.Notes == nil {
		return nil, errors.New("no notes folder is set up for " + t.Profile)
	}
	// A skill file is in use once it is read, so writing one is adopting it. Only
	// a person does that, wherever the two folders are.
	except := slices.Clone(p.Notes.Private)
	notes, skills := RealPath(p.Notes.Folder), RealPath(e.skillsDir())
	if core.Within(notes, []string{skills}) {
		return nil, errors.New("the notes folder is inside the skills folder, which tasks cannot use")
	}
	if rel, err := filepath.Rel(notes, skills); err == nil && filepath.IsLocal(rel) {
		if hidden := strings.HasPrefix(rel, ".") || strings.Contains(rel, "/."); !hidden { // those are out of reach anyway
			except = append(except, rel)
		}
	}
	changelog := p.Notes.Changelog
	if changelog == "" && len(t.Spec.NotesWrite) > 0 {
		changelog = defaultChangelog(except) // as kbFor: unset must not refuse every write
	}
	return memory.OpenNotes(memory.NoteScope{Root: p.Notes.Folder, Include: t.Spec.Notes, Exclude: except,
		Write: t.Spec.NotesWrite, Changelog: changelog})
}

// ownSavesFirst puts what this task itself remembered, when it matches
// the query, at the front of a recall. A task that saved a fact and then
// asked for it back could miss it entirely — crowded out of the limit by
// chunks and episodes, or filtered by the query's stopwords — and report
// that nothing was remembered, which reads as the save having failed.
func (e *Engine) ownSavesFirst(t core.Task, g memory.Grant, query string, hits []memory.Hit) []memory.Hit {
	words := strings.FieldsFunc(strings.ToLower(query), func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < '0' || r > '9')
	})
	var want []string
	for _, w := range words {
		if len(w) >= 2 {
			want = append(want, w)
		}
	}
	if len(want) == 0 {
		return hits
	}
	have := map[string]bool{}
	for _, h := range hits {
		have[h.ID] = true
	}
	var own []memory.Hit
	e.memory.Read(func(s *memory.State) error {
		for _, r := range s.List(g) {
			if r.Kind != memory.KindFact || r.Superseded != "" || have[r.ID] ||
				!slices.Contains(r.Tasks, t.ID) {
				continue
			}
			tokens := map[string]bool{}
			for _, w := range strings.FieldsFunc(strings.ToLower(
				r.Subject+" "+r.Value+" "+r.Text+" "+r.Quote), func(r rune) bool {
				return (r < 'a' || r > 'z') && (r < '0' || r > '9')
			}) {
				tokens[w] = true
			}
			match := false
			for _, w := range want {
				if tokens[w] {
					match = true
					break
				}
				if len(w) >= 4 {
					for tok := range tokens {
						if strings.HasPrefix(tok, w) || strings.HasPrefix(w, tok) && len(tok) >= 4 {
							match = true
							break
						}
					}
				}
				if match {
					break
				}
			}
			if match {
				own = append(own, memory.Hit{Record: r})
			}
		}
		return nil
	})
	if len(own) == 0 {
		return hits
	}
	out := append(own, hits...)
	if len(out) > 8 {
		out = out[:8]
	}
	return out
}
