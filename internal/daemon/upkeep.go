package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"zmora/internal/core"
	"zmora/internal/learn"
	"zmora/internal/memory"
	"zmora/internal/model"
)

// Upkeep is the work the harness gives itself on a schedule: turn what finished
// tasks left behind into facts, and what keeps going wrong into findings. A model
// only reads and answers; core.Job checks the answer and this file uses it.

const (
	mergeAfter  = 30 * 24 * time.Hour // when repeated episodes become one
	readAtOnce  = 8                   // episodes in one task
	readBytes   = 12_000
	readTasks   = 25 // per run
	readTries   = 3  // for an episode that no answer says anything about
	lookBack    = 28 * 24 * time.Hour
	mergeAtOnce = 40 // facts compared in one task
	minTrouble  = 2  // tasks, before it is a pattern
	maxTroubles = 20
)

// trust is how far to believe a fact, by who read it: a model on the person's own
// hardware or a bigger one. Its quote was checked either way.
func (e *Engine) trust(t core.Task) float64 {
	evs, _ := e.store.Events(t.ID, 0, 0)
	for _, ev := range slices.Backward(evs) {
		var p core.ModelRequested
		if ev.Type == core.EvModelRequested && json.Unmarshal(ev.Payload, &p) == nil {
			if p.Billing == model.Free {
				return 0.6
			}
			break
		}
	}
	return 0.8
}

// observeJobs folds which records were read and which answers wait to be used.
// Needs mu.
func (e *Engine) observeJobs(ev core.Event, t core.Task) {
	if j := t.Spec.Job; j != nil && j.Kind == core.JobFacts {
		e.observeReading(t)
	}
	switch ev.Type {
	case core.EvTaskCompleted:
		if t.Spec.Job != nil {
			e.answers[t.ID] = true
		}
	case core.EvJobApplied:
		var p core.JobApplied
		json.Unmarshal(ev.Payload, &p)
		delete(e.answers, p.Task)
		e.applied[p.Task] = p
	}
}

// observeReading notes which episodes a task has read or is still reading. What it
// ended without an answer for is free again. Needs mu.
func (e *Engine) observeReading(t core.Task) {
	had, there := e.readers[t.ID]
	if there && !core.Settled(t) {
		return // the usual case, for every step it takes
	}
	var has []string
	left := map[string]bool{}
	if core.Settled(t) {
		for _, id := range t.Spec.Job.Unread(t) {
			left[id] = true
		}
	}
	for _, it := range t.Spec.Job.Items {
		if !there { // once, whether its first event is still there or only the one that stands for all
			e.handed[it.Ref]++
		}
		if !left[it.ID] {
			has = append(has, it.Ref)
		}
	}
	for _, ref := range had {
		e.read[ref]--
	}
	for _, ref := range has {
		e.read[ref]++
	}
	e.readers[t.ID] = has
}

func job(goal string, j core.Job) core.Spec {
	return core.Normalize(core.Spec{Goal: goal, Tier: j.Role(), Lifetime: core.Board, Playbook: "extraction", Scope: []string{"."}, Output: core.ReadOnly,
		Brief:        "Work of the harness on its own records. The records are attached; the answer is checked against them.",
		Verification: "the harness checks each statement against the record it names", Capabilities: []string{"read"}, Job: &j})
}

// startMemory merges old episodes and starts reading the new ones. It returns the
// last task it made. scheduleID and due name the schedule window it runs for:
// the fan-out tasks get deterministic ids and numbered titles from them, so a
// repeat of the window finds the tasks already there instead of making eight
// identically titled copies again (Dec 29).
func (e *Engine) startMemory(profile, scheduleID, due string) (id string, err error) {
	g := memory.Grant{Profile: profile}
	err = e.record(func() (evs []core.Event, err error) {
		err = e.memory.Read(func(s *memory.State) error {
			ev, p, err := s.Consolidate(g, time.Now().Add(-mergeAfter))
			if err == nil && len(p.Groups) > 0 {
				evs = append(evs, ev)
			}
			return err
		})
		return evs, err
	})
	if err != nil {
		return "", err
	}
	if id, err = e.startMerge(profile, scheduleID, due); err != nil || !e.does(profile, core.RoleMemory) {
		return id, err
	}
	if e.unfitNow(profile, core.RoleMemory) != "" {
		e.tryFree(profile) // what was not read waits for the next time
		return id, nil
	}
	var fresh []memory.Record
	var known []string // "subject = value", newest first
	seenSubject := map[string]bool{}
	e.mu.Lock() // always before the index's own lock
	err = e.memory.Read(func(s *memory.State) error {
		for _, r := range s.List(g) { // newest first
			switch {
			case r.Kind == memory.KindFact && r.Subject != "" && r.Superseded == "" && len(known) < 300 && !seenSubject[strings.ToLower(r.Subject)]:
				seenSubject[strings.ToLower(r.Subject)] = true
				known = append(known, r.Subject+" = "+r.Value)
			case r.Kind == memory.KindEpisode && !e.wasRead(r) && !e.wrong(r.Task):
				fresh = append(fresh, r)
			}
		}
		return nil
	})
	tried := maps.Clone(e.handed)
	e.mu.Unlock()
	if err != nil {
		return "", err
	}
	slices.Reverse(fresh)
	var batches []core.Job
	for len(fresh) > 0 && len(batches) < readTasks {
		j := core.Job{Kind: core.JobFacts}
		size := 0
		for len(fresh) > 0 && len(j.Items) < readAtOnce {
			// What was passed over before is read by itself, so that it cannot take
			// others down with it.
			again := tried[fresh[0].ID] > 0
			if again && len(j.Items) > 0 {
				break
			}
			text, made := e.episodeText(fresh[0])
			if size += len(text); size > readBytes && len(j.Items) > 0 {
				break
			}
			j.Items = append(j.Items, core.JobItem{ID: fmt.Sprintf("r%d", len(j.Items)+1), Ref: fresh[0].ID, Text: text, Made: made})
			fresh = fresh[1:]
			if again {
				break
			}
		}
		j.Known = knownFor(known, j.Items)
		batches = append(batches, j)
	}
	keys := make([]string, len(batches))
	seen := map[string]bool{}
	for i := range batches {
		keys[i] = core.ScheduleTaskID(scheduleID, due, i)
		if _, there := e.Task(keys[i]); there {
			seen[keys[i]] = true
			id = keys[i]
		}
	}
	for _, i := range core.DedupeKeys(keys, seen) {
		j := batches[i]
		goal := core.FanOutGoal(fmt.Sprintf("Note what %s taught", count(len(j.Items), "finished task")), i, len(batches))
		if err := e.create(profile, keys[i], job(goal, j), nil); err != nil {
			return keys[i], err
		}
		id = keys[i]
	}
	return id, nil
}

func count(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}

// startMerge has the facts read that could be the same: the same value under
// different subjects. Its id is keyed by the schedule window, like the
// reading tasks beside it, so a repeat of the window finds the task already
// there and a later window may try again after a failure. (The id used to
// be a hash of the fact set: one failed merge then barred that set for
// ever, and nothing tied the task to the window that made it.) A set a
// finished merge already read is not read again.
func (e *Engine) startMerge(profile, scheduleID, due string) (id string, err error) {
	if !e.does(profile, core.RoleMerge) {
		return "", nil
	}
	var facts []memory.Record
	err = e.memory.Read(func(s *memory.State) error {
		facts = s.Alike(memory.Grant{Profile: profile}, mergeAtOnce)
		return nil
	})
	if err != nil || len(facts) == 0 {
		return "", err
	}
	j := core.Job{Kind: core.JobMerge}
	refs := map[string]bool{}
	for i, f := range facts {
		j.Items = append(j.Items, core.JobItem{ID: fmt.Sprintf("r%d", i+1), Ref: f.ID, Text: fmt.Sprintf("%s\nAbout: %s\nValue: %s", f.Text, f.Subject, f.Value)})
		refs[f.ID] = true
	}
	id = core.ScheduleTaskID(scheduleID+"/"+core.JobMerge, due, 0)
	if _, there := e.Task(id); there {
		return id, nil // this window already made it
	}
	for _, t := range e.Tasks() {
		if t.Profile != profile || t.Spec.Job == nil || t.Spec.Job.Kind != core.JobMerge {
			continue
		}
		same := len(t.Spec.Job.Items) == len(refs)
		for _, it := range t.Spec.Job.Items {
			same = same && refs[it.Ref]
		}
		// Read already, or being read now: either way not again. A failed,
		// blocked or killed merge does not bar the set; this window retries.
		if same && (t.State == core.StateDone || !core.Settled(t)) {
			return "", nil
		}
	}
	return id, e.create(profile, id, job(fmt.Sprintf("See which of %s say the same", count(len(facts), "fact")), j), nil)
}

func (e *Engine) useMerge(t core.Task, p *core.JobApplied) error {
	var a core.MergeAnswer
	if err := json.Unmarshal(t.Result.Evidence, &a); err != nil {
		p.Refused = []string{err.Error()}
		return nil
	}
	by := refs(t.Spec.Job)
	for _, g := range a.Same {
		var ids []string
		for _, x := range g {
			ids = append(ids, by[x].Ref)
		}
		err := e.tally(p, func() (ev core.Event, err error) {
			err = e.memory.Read(func(s *memory.State) (err error) {
				if joined(s, t.Profile, ids) {
					return memory.ErrKnown // before a restart
				}
				ev, err = s.Join(memory.Grant{Profile: t.Profile}, ids, t.ID)
				return err
			})
			return ev, err
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func joined(s *memory.State, profile string, ids []string) bool {
	first := ""
	for _, x := range ids {
		r, ok := s.Get(memory.Grant{Profile: profile}, x)
		if !ok || first != "" && r.ID != first {
			return false
		}
		first = r.ID
	}
	return true
}

// wasRead needs mu.
func (e *Engine) wasRead(r memory.Record) bool {
	done := func(x string) bool { return e.read[x] > 0 || e.handed[x] >= readTries }
	if done(r.ID) || len(r.Merged) == 0 {
		return done(r.ID)
	}
	return !slices.ContainsFunc(r.Merged, func(x string) bool { return !done(x) })
}

// episodeText is what a reader sees of a finished task, and the files it wrote. Why
// answers were refused on the way is left out: that is about the harness, and
// startTrouble looks at it.
//
// The person's own words are in it, labelled. They used to be left out — the
// reader saw only goal and result run together — so a preference, rule or
// correction stated in the brief ("never deploy on Fridays", "her birthday
// is December 27") could not become a fact at all, and who said what was a
// guess (measured: speaker right 0/17 for the 9B, person facts found 0).
// Labels make speaker and status read off the record instead.
func (e *Engine) episodeText(r memory.Record) (text string, made []string) {
	text, _, _ = strings.Cut(r.Text, memory.ProblemsMark)
	t, ok := e.Task(r.Task)
	if !ok {
		return text, nil
	}
	var b strings.Builder
	b.WriteString("Person asked: " + strings.TrimSpace(t.Spec.Goal))
	if brief := strings.TrimSpace(t.Spec.Brief); brief != "" {
		b.WriteString("\n" + core.Ends(brief, 3000))
	}
	if t.Result == nil {
		b.WriteString("\nAgent result (" + t.State + "): " + short(t.Detail, 600))
		return b.String(), nil
	}
	b.WriteString("\nAgent result (" + t.State + "): " + core.Ends(strings.TrimSpace(t.Result.Summary), 4000))
	if ev := string(t.Result.Evidence); len(ev) > 0 {
		if len(ev) > 1200 {
			ev = strings.ToValidUTF8(ev[:1200], "") + "..."
		}
		b.WriteString("\nEvidence: " + ev)
	}
	return b.String(), t.Result.Artifacts
}

// trouble is a counted problem as it travels through a job.
type trouble struct {
	learn.Cause
	Count int      `json:"count"`
	Tasks []string `json:"tasks"`
}

// does says whether a role is on for a person.
func (e *Engine) does(profile, role string) bool { return e.cfg.Settings.Config().Does(profile, role) }

func (e *Engine) startTrouble(profile, id string) (string, error) {
	if !e.does(profile, core.RoleTrouble) {
		return "", nil
	}
	e.mu.Lock()
	list := e.learned.Unexplained(profile, stamp(time.Now().Add(-lookBack)), minTrouble)
	e.mu.Unlock()
	if len(list) == 0 {
		return "", nil
	}
	j := core.Job{Kind: core.JobTrouble}
	for i, g := range list[:min(len(list), maxTroubles)] {
		ref, _ := json.Marshal(trouble{g.Cause(), g.Count, g.Tasks[:min(len(g.Tasks), 50)]})
		var b strings.Builder
		fmt.Fprintf(&b, "%s: %s\nTier: %s. Seen %d times in %d tasks.", g.Class, g.Reason, g.Tier, g.Count, len(g.Tasks))
		if g.Skill != "" {
			b.WriteString(" Skill in use: " + g.Skill + ".")
		}
		for _, x := range g.Tasks[max(0, len(g.Tasks)-3):] {
			t, _ := e.Task(x)
			fmt.Fprintf(&b, "\n- %s: %s, after %s", t.Spec.Goal, t.State, count(core.StepCount(t), "step"))
			for _, why := range append(slices.Clone(t.Prior), t.Detail) {
				if why != "" {
					b.WriteString("; " + short(why, 200))
				}
			}
		}
		j.Items = append(j.Items, core.JobItem{ID: fmt.Sprintf("r%d", i+1), Ref: string(ref), Text: b.String()})
	}
	return id, e.create(profile, id, job(fmt.Sprintf("Explain %s", count(len(j.Items), "repeated problem")), j), nil)
}

func short(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "..."
}

// useAnswers puts checked answers to use. A crash in the middle means it runs again:
// what was recorded already is recognized.
func (e *Engine) useAnswers(ctx context.Context) error {
	return every(ctx, time.Second, func(context.Context) error {
		e.mu.Lock()
		var ids []string
		for id := range e.answers {
			ids = append(ids, id)
		}
		stopped := e.halted != nil
		e.mu.Unlock()
		if stopped {
			return nil
		}
		slices.Sort(ids)
		for _, id := range ids {
			t, _ := e.Task(id)
			p := core.JobApplied{Task: id, Kind: t.Spec.Job.Kind}
			var err error
			switch p.Kind {
			case core.JobFacts:
				err = e.useFacts(t, &p)
			case core.JobMerge:
				err = e.useMerge(t, &p)
			case core.JobTrouble:
				err = e.useTrouble(t, &p)
			}
			if err == nil {
				err = e.commit(core.EvJobApplied, t.Profile, "", p)
			}
			if err != nil {
				return err
			}
		}
		return nil
	})
}

// tally records one event of an answer. What the rules refuse is counted; only a
// log that cannot be written is an error.
func (e *Engine) tally(p *core.JobApplied, make func() (core.Event, error)) error {
	var no error
	err := e.record(func() ([]core.Event, error) {
		ev, err := make()
		no = err
		return one(ev, nil)
	})
	switch {
	case err != nil:
		return err
	case errors.Is(no, memory.ErrKnown):
		p.Known++
	case no != nil:
		p.Refused = append(p.Refused, short(no.Error(), 200))
	default:
		p.Made++
	}
	return nil
}

func refs(j *core.Job) map[string]core.JobItem {
	out := map[string]core.JobItem{}
	for _, it := range j.Items {
		out[it.ID] = it
	}
	return out
}

func (e *Engine) useFacts(t core.Task, p *core.JobApplied) error {
	a, err := t.Spec.Job.Read(t.Result.Evidence)
	if err != nil {
		p.Refused = []string{err.Error()}
		return nil
	}
	g := memory.Grant{Profile: t.Profile}
	for _, why := range a.Dropped {
		p.Refused = append(p.Refused, short(why, 200))
	}
	for _, it := range t.Spec.Job.Items {
		for _, f := range a.Good[it.ID] {
			err := e.tally(p, func() (ev core.Event, err error) {
				err = e.memory.Read(func(s *memory.State) (err error) {
					ev, err = s.Learn(g, memory.Fact{Claim: f.Claim, Subject: f.Subject, Value: f.Value,
						Source: it.Ref, Confidence: e.trust(t), Quote: f.Quote, Speaker: f.Speaker, Status: f.Status}, false)
					return err
				})
				return ev, err
			})
			if err != nil {
				return err
			}
		}
	}
	return nil
}

func (e *Engine) useTrouble(t core.Task, p *core.JobApplied) error {
	var a core.TroubleAnswer
	if err := json.Unmarshal(t.Result.Evidence, &a); err != nil {
		p.Refused = []string{err.Error()}
		return nil
	}
	by := refs(t.Spec.Job)
	for _, x := range a.Findings {
		f := learn.Finding{Task: t.ID, Problem: x.Problem, Fix: x.Fix, Level: x.Level, Enforcer: x.Enforcer}
		for _, id := range x.Signals {
			var c trouble
			json.Unmarshal([]byte(by[id].Ref), &c)
			if slices.Contains(f.Causes, c.Cause) {
				continue
			}
			f.Causes = append(f.Causes, c.Cause)
			f.Count += c.Count
			for _, x := range c.Tasks {
				if !slices.Contains(f.Tasks, x) {
					f.Tasks = append(f.Tasks, x)
				}
			}
		}
		if err := e.tally(p, func() (core.Event, error) { return e.learned.Find(t.Profile, f) }); err != nil {
			return err
		}
	}
	// Findings are where drafting starts: enough open skill-level trouble
	// and the harness gives itself a task to draft the skill, as a
	// proposal for the person. Same scheduled pipeline, no parallel one.
	return e.maybeDraftFromFindings(t.Profile)
}

// draftAfterFindings is how much open skill-level trouble drafts a skill:
// two findings, or one that keeps happening in three tasks.
const draftAfterFindings = 2

func (e *Engine) maybeDraftFromFindings(profile string) error {
	var open []learn.Found
	for _, f := range e.Findings(profile) {
		if f.Status == learn.FindingOpen && f.Level == "skill" {
			open = append(open, f)
		}
	}
	enough := len(open) >= draftAfterFindings
	for _, f := range open {
		enough = enough || len(f.SinceTasks) >= 3
	}
	if !enough {
		return nil
	}
	// Findings a drafting task already covers are not drafted again; the
	// brief names them, so the record itself is the dedupe.
	var fresh []learn.Found
	for _, f := range open {
		covered := false
		for _, t := range e.Tasks() {
			if t.Profile == profile && t.Spec.DraftOnly && strings.Contains(t.Spec.Brief, f.ID) {
				covered = true
			}
		}
		if !covered {
			fresh = append(fresh, f)
		}
	}
	if len(fresh) == 0 {
		return nil
	}
	var b strings.Builder
	b.WriteString("Repeated trouble has been counted in finished tasks, and the fix for it is a skill: words a later task is given before it makes the same mistake. Draft it.\n\n")
	for _, f := range fresh {
		fmt.Fprintf(&b, "Finding %s (seen %d times in %d tasks): %s\nWhat would stop it: %s\nTasks it happened in: %s\n\n",
			f.ID, f.Count, len(f.Tasks), f.Problem, f.Fix, strings.Join(f.Tasks, ", "))
	}
	b.WriteString("Call skill_list first. If a kept skill already covers this, update that one with skill_write (same name: it becomes the next version, the old one is kept); otherwise skill_write a new one. Body: concrete steps that would have stopped the trouble above, pitfalls, how you tell it worked. Why: name the findings. Leave tasks out of skill_write: the tasks above failed, so they are the reason, not evidence it works. This drafts a proposal for your person to decide under Skills; it is not in use until they say so, and nothing else is yours to change.")
	sp := core.Normalize(core.Spec{
		Goal: "Draft a skill from repeated trouble", Brief: b.String(),
		Tier: core.TierOrchestrator, Lifetime: core.Board, Playbook: "none",
		Scope: []string{"."}, Output: core.ReadOnly, ChangesNothing: true,
		Verification: "a skill proposal is waiting under Skills, naming the findings",
		Capabilities: []string{"read", "work"}, DraftOnly: true,
	})
	id := newID("t_")
	if err := e.create(profile, id, e.normal(profile, sp), nil); err != nil {
		return err
	}
	return e.noteChange(profile, "repeated trouble (%d open skill findings) started drafting task %s; its skill waits as a proposal under Skills", len(fresh), id)
}

// Findings lists what keeps going wrong for one person, worst first.
func (e *Engine) Findings(profile string) []learn.Found {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.learned.Findings(profile)
}

// Judge records what a person decided about a finding.
func (e *Engine) Judge(profile string, j learn.Judged) error {
	return e.record(func() ([]core.Event, error) { return one(e.learned.Judge(profile, j)) })
}

// knownFor picks the subjects a batch might be about: those sharing a word
// with its records first (so a correction reuses the exact subject and
// replaces the old value), then the newest, at most 40. The whole list
// newest-first used to crowd out the one subject that mattered.
func knownFor(known []string, items []core.JobItem) []string {
	words := map[string]bool{}
	for _, it := range items {
		for _, w := range strings.FieldsFunc(strings.ToLower(it.Text), func(r rune) bool {
			return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9')
		}) {
			if len(w) >= 4 {
				words[w] = true
			}
		}
	}
	var relevant, rest []string
	for _, k := range known {
		subject, _, _ := strings.Cut(k, " = ")
		hit := false
		for _, w := range strings.Fields(strings.ToLower(subject)) {
			hit = hit || words[w]
		}
		if hit {
			relevant = append(relevant, k)
		} else {
			rest = append(rest, k)
		}
	}
	out := append(relevant, rest...)
	if len(out) > 40 {
		out = out[:40]
	}
	return out
}
