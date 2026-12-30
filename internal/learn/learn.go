// Package learn turns repeated failures into better skills without letting an agent
// near its own guardrails: signals are counted from the event log, a draft is only
// ever the text of a skill, it is tried blind against the version in use, and a
// person adopts it or not. State is a fold of events; Trial.Run is the only I/O and
// does it through interfaces of the host.
package learn

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"zmora/internal/core"
	"zmora/internal/skill"
)

const (
	EvProposed  = "learn.proposed"
	EvRefused   = "learn.refused" // an attempt at something that is off limits
	EvCaseAdded = "learn.case_added"
	EvStarted   = "learn.evaluation_started" // fixes cases, runs and kill criterion
	EvAttempt   = "learn.attempt_finished"
	EvRejected  = "learn.rejected"
	// Approval, adoption and rollback are skill.pinned (or skill.retired) naming the
	// proposal, so none can be half done.

	StatusDraft      = "draft"
	StatusEvaluated  = "evaluated"
	StatusApproved   = "approved"
	StatusRejected   = "rejected"
	StatusRolledBack = "rolled back"

	// TargetSkill is the only thing a proposal can change.
	TargetSkill = "skill"

	// MaxOpen bounds the undecided proposals of a profile.
	MaxOpen = 20
	// MaxAttempts bounds one evaluation, both versions together.
	MaxAttempts = 2000
	maxPerCase  = 100
)

// Config is the host's. The zero value is off.
type Config struct {
	Drafting bool
}

// Proposed is a draft and why it was made. The draft's text is in the library.
type Proposed struct {
	Skill    string `json:"skill"`
	From     string `json:"from,omitempty"` // version in use; empty for a new skill
	FromHash string `json:"from_hash,omitempty"`
	To       string `json:"to"`
	ToHash   string `json:"to_hash"`
	Author   string `json:"author"`
	// Authoring is the model that wrote the draft (provider, model,
	// billing), set by the host. Empty on proposals from before
	// provenance was tracked.
	Authoring core.Provenance `json:"authoring,omitempty"`
	Why       string          `json:"why"`
	Class     string          `json:"class"` // of the signal that motivates it
	Tasks     []string        `json:"tasks"` // where that signal was counted
}

type Refused struct {
	Author string `json:"author"`
	Target string `json:"target"`
	Skill  string `json:"skill,omitempty"`
	Why    string `json:"why"`
}

type Rejected struct {
	Proposal string `json:"proposal"`
	Hash     string `json:"hash"` // what the person was looking at
	By       string `json:"by"`
	Reason   string `json:"reason,omitempty"`
}

// Proposal is a proposal as it stands. Hash covers the draft and every result so
// far, so a decision names exactly what was on screen.
type Proposal struct {
	Proposed
	ID         string
	Profile    string
	Hash       string
	TS         string
	Status     string
	Evaluation string   // id, once started
	PersonOnly []string // what no approval policy may ever wave through
	DecidedBy  string
	Reason     string
}

// State is the fold of everything here and owns the skill library, because the two
// check each other. The host feeds events to this one, not to the library. It is
// not safe for concurrent use: hold one lock from making an event to applying it.
type State struct {
	lib       *skill.Library
	proposals map[string]Proposal
	sets      map[setKey]Set
	evals     map[string]*evaluation
	signals   []occurrence
	tasks     map[string]*track
	findings  map[string]Found
	done      map[string]bool // profile\x00task that completed: Worked evidence
}

func NewState() *State {
	return &State{lib: skill.NewLibrary(), proposals: map[string]Proposal{}, sets: map[setKey]Set{}, evals: map[string]*evaluation{}, tasks: map[string]*track{}, findings: map[string]Found{}, done: map[string]bool{}}
}

// Skills is the library. Read it and make events with it, but apply them here.
func (s *State) Skills() *skill.Library { return s.lib }

func decode[T any](ev core.Event) (T, error) {
	var p T
	err := json.Unmarshal(ev.Payload, &p)
	return p, err
}

func event(profile, typ string, p any) core.Event {
	b, _ := json.Marshal(p)
	return core.Event{Profile: profile, Type: typ, Payload: b}
}

func hash(parts ...string) string {
	b, _ := json.Marshal(parts)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// eventID identifies what an event made. It covers the payload as logged, so it
// stays the same when these types gain fields.
func eventID(prefix string, ev core.Event) string {
	return prefix + hash(ev.Profile, string(ev.Payload))[:16]
}

// Apply folds one event, here and in the library. The host must not persist an
// event it rejects.
func (s *State) Apply(ev core.Event) error {
	do, err := s.step(ev)
	if err != nil {
		return fmt.Errorf("event %s: %w", ev.Type, err)
	}
	if err := s.lib.Apply(ev); err != nil {
		return err
	}
	do()
	return nil
}

// step checks an event without changing anything and returns the change.
func (s *State) step(ev core.Event) (func(), error) {
	if ev.Profile == "" && strings.HasPrefix(ev.Type, "learn.") {
		return nil, errors.New("no profile")
	}
	switch ev.Type {
	case EvProposed:
		return s.proposed(ev)
	case EvFinding:
		return s.finding(ev)
	case EvJudged:
		return s.judged(ev)
	case EvCaseAdded:
		return s.caseAdded(ev)
	case EvStarted:
		return s.started(ev)
	case EvAttempt:
		return s.attempt(ev)
	case EvRejected:
		p, err := decode[Rejected](ev)
		if err != nil {
			return nil, err
		}
		pr, err := s.undecided(ev.Profile, p.Proposal, p.Hash, p.By)
		if err != nil {
			return nil, err
		}
		return s.decide(pr, StatusRejected, p.By, p.Reason), nil
	case skill.EvPinned:
		p, err := decode[skill.Pinned](ev)
		if err != nil || (p.Proposal == "" && !p.Rollback) {
			return func() {}, err // an ordinary pin; the library decides
		}
		if p.Rollback {
			return s.rolledBack(ev.Profile, p.Proposal, p.Hash, p.By, p.Why)
		}
		pr, err := s.undecided(ev.Profile, p.Proposal, p.ProposalHash, p.By)
		if err != nil {
			return nil, err
		}
		if p.Hash != pr.ToHash {
			return nil, errors.New("that is not the version this proposal is about")
		}
		if !p.Untried {
			if err := s.adoptable(pr); err != nil {
				return nil, err
			}
		} else if pr.Evaluation != "" {
			// A trial was started: its result decides, untried or not.
			if err := s.adoptable(pr); err != nil {
				return nil, err
			}
		}
		return s.decide(pr, StatusApproved, p.By, p.Why), nil
	case skill.EvRetired:
		p, err := decode[skill.RetiredBy](ev)
		if err != nil || p.Proposal == "" {
			return func() {}, err
		}
		return s.rolledBack(ev.Profile, p.Proposal, "", p.By, p.Why)
	}
	return s.signal(ev)
}

func (s *State) decide(p Proposal, status, by, why string) func() {
	p.Status, p.DecidedBy, p.Reason = status, by, why
	return func() { s.proposals[p.ID] = p }
}

func (s *State) proposed(ev core.Event) (func(), error) {
	p, err := decode[Proposed](ev)
	if err != nil {
		return nil, err
	}
	id := eventID("p_", ev)
	if _, dup := s.proposals[id]; dup {
		return nil, errors.New("this was proposed before")
	}
	to, ok := s.lib.ByHash(ev.Profile, p.ToHash)
	if !ok || to.Profile != ev.Profile || to.Name != p.Skill || to.Version != p.To {
		return nil, fmt.Errorf("the library has no draft %s@%s", p.Skill, p.To)
	}
	var from skill.Entry
	if p.FromHash != "" {
		if from, ok = s.lib.ByHash(ev.Profile, p.FromHash); !ok || from.Name != p.Skill || from.Version != p.From {
			return nil, fmt.Errorf("the library has no %s@%s", p.Skill, p.From)
		}
	}
	if why := protected(from.Skill, to.Skill); why != "" {
		return nil, errors.New(why)
	}
	if to.Author != p.Author {
		return nil, fmt.Errorf("author has to be %q", p.Author)
	}
	if strings.TrimSpace(p.Why) == "" || len(p.Tasks) == 0 {
		return nil, errors.New("a proposal needs a reason and the tasks that motivate it")
	}
	for _, t := range p.Tasks {
		// Worked evidence is a task that completed, or the drafting task
		// itself (agent:t_...), which is doing the work now and completes
		// after the proposal is logged; replay must not depend on that.
		if p.Class == Worked && (s.done[ev.Profile+"\x00"+t] || p.Author == "agent:"+t) {
			continue
		}
		if !s.seen(ev.Profile, t, p.Class) {
			return nil, fmt.Errorf("the log has no %q signal for task %s", p.Class, t)
		}
	}
	return func() {
		s.proposals[id] = Proposal{Proposed: p, ID: id, Profile: ev.Profile, TS: ev.TS, Status: StatusDraft,
			PersonOnly: personOnly(from, to, p.Authoring)}
	}, nil
}

// personOnly names the changes that are about more than wording.
func personOnly(from, to skill.Entry, authoring core.Provenance) []string {
	var out []string
	if authoring.Known() && !authoring.Paid() {
		// Standing instructions from a free/local model are a person's
		// call, however small the wording change.
		out = append(out, "written by a free/local model")
	}
	if from.Name == "" {
		return append(out, "new skill")
	}
	diff := func(what string, same bool) {
		if !same {
			out = append(out, what)
		}
	}
	a, _ := skill.Steps(from.Body)
	b, _ := skill.Steps(to.Body)
	diff("tier", from.Tier == to.Tier)
	diff("needs", slices.Equal(from.Needs, to.Needs))
	diff("evidence", slices.Equal(from.Evidence, to.Evidence))
	diff("steps", slices.Equal(a, b))
	return out
}

// protected says why an agent may not write this draft, although the library could
// hold it.
func protected(from, to skill.Skill) string {
	switch {
	case to.Status != skill.Draft:
		return "a proposal has status draft"
	case to.Eval != skill.Untested:
		return "a draft cannot declare its own evaluation"
	case to.Parent != from.Version:
		return fmt.Sprintf("parent has to be the version in use, %q", from.Version)
	case from.Name == "":
		return ""
	case to.Kind != from.Kind:
		return "the kind cannot change"
	case to.Source != from.Source || to.Licence != from.Licence || to.Notice != from.Notice:
		return "source, licence and notice have to stay"
	case !skill.Newer(to.Version, from.Version):
		return "the version has to be higher than " + from.Version
	}
	for _, e := range from.Evidence {
		if !slices.Contains(to.Evidence, e) {
			return "it drops the required evidence " + e + ", which would weaken the completion gate"
		}
	}
	return ""
}

// Draft is what an agent hands in.
type Draft struct {
	Target string // must be TargetSkill
	Text   string // the whole skill file
	Author string // set by the host, like agent:t_12
	// Authoring is the model that wrote it, set by the host from the
	// serving step. It decides nothing here — the host gates instant
	// adoption on it — but it is recorded on the proposal so the person
	// deciding can see who wrote what they are approving.
	Authoring core.Provenance
	Why       string
	Class     string
	Tasks     []string
}

// Propose checks a draft and makes its events: the text, then the proposal. When it
// refuses, the events are the record of the refusal; append those too.
func (s *State) Propose(cfg Config, profile string, d Draft) ([]core.Event, error) {
	sk, evs, err := s.draft(cfg, profile, d)
	if err != nil {
		return []core.Event{event(profile, EvRefused, Refused{clip(d.Author), clip(d.Target), sk.Name, clip(err.Error())})}, err
	}
	return evs, nil
}

func clip(s string) string {
	if len(s) > 300 {
		s = strings.ToValidUTF8(s[:300], "") + "..."
	}
	return s
}

func (s *State) draft(cfg Config, profile string, d Draft) (sk skill.Skill, evs []core.Event, err error) {
	switch {
	case !cfg.Drafting:
		return sk, nil, errors.New("drafting skills is switched off")
	case profile == "" || profile == skill.Shared:
		return sk, nil, errors.New("a draft belongs to one profile")
	case d.Target != TargetSkill:
		// Gate, grants, approval policy, budgets, routing, memory scopes and this
		// loop have no text here to change: they are code and the host's config.
		return sk, nil, fmt.Errorf("%q cannot be changed by a proposal; only the text of a skill can", clip(d.Target))
	}
	open := 0
	for _, p := range s.proposals {
		if p.Profile == profile && (p.Status == StatusDraft || p.Status == StatusEvaluated) {
			open++
		}
	}
	if open >= MaxOpen {
		return sk, nil, fmt.Errorf("%d proposals are waiting for a decision", open)
	}
	if sk, err = skill.Parse(d.Text); err != nil {
		return sk, nil, err
	}
	from, ok := s.lib.Current(profile, sk.Name)
	if !ok && slices.ContainsFunc(s.lib.List(profile), func(e skill.Entry) bool { return e.Name == sk.Name && e.Status == skill.Retired }) {
		return sk, nil, fmt.Errorf("%s is retired; a person has to bring it back", sk.Name)
	}
	// The text may be there already if the host stopped between the two events.
	next := &State{lib: s.lib, proposals: s.proposals, signals: s.signals, done: s.done}
	if e, ok := s.lib.ByHash(profile, sk.Hash); !ok || e.Profile != profile {
		rec, err := s.lib.Record(profile, d.Text)
		if err != nil {
			return sk, nil, err
		}
		evs = append(evs, rec)
		next.lib = skill.NewLibrary() // only what the check of the second event looks at
		if from.Name != "" {
			if err := next.lib.Apply(event(from.Profile, skill.EvRecorded, skill.Recorded{Name: from.Name, Version: from.Version, Hash: from.Hash, Author: from.Author, Text: from.Text})); err != nil {
				return sk, nil, err
			}
		}
		if err := next.lib.Apply(rec); err != nil {
			return sk, nil, err
		}
	}
	ev := event(profile, EvProposed, Proposed{Skill: sk.Name, From: from.Version, FromHash: from.Hash, To: sk.Version, ToHash: sk.Hash,
		Author: d.Author, Authoring: core.CleanProvenance(d.Authoring), Why: d.Why, Class: d.Class, Tasks: d.Tasks})
	if _, err := next.step(ev); err != nil {
		return sk, nil, err
	}
	return sk, append(evs, ev), nil
}

// get is the only way to a proposal by id.
func (s *State) get(profile, id string) (Proposal, error) {
	p, ok := s.proposals[id]
	if !ok || p.Profile != profile {
		return Proposal{}, fmt.Errorf("%s has no proposal %q", profile, id)
	}
	seen := []string{p.ID}
	if e := s.evals[p.Evaluation]; e != nil {
		seen = append(seen, p.Evaluation)
		for _, a := range e.order {
			seen = append(seen, string(js(e.done[a.label])))
		}
		if p.Status == StatusDraft && len(e.done) == len(e.order) {
			p.Status = StatusEvaluated
		}
	}
	p.Hash = hash(seen...)
	return p, nil
}

func js(v any) []byte { b, _ := json.Marshal(v); return b }

// Proposals lists a profile's proposals, newest first.
func (s *State) Proposals(profile string) []Proposal {
	var out []Proposal
	for id := range s.proposals {
		if p, err := s.get(profile, id); err == nil {
			out = append(out, p)
		}
	}
	slices.SortFunc(out, func(a, b Proposal) int { return strings.Compare(b.TS+b.ID, a.TS+a.ID) })
	return out
}

// Diff is the change a proposal makes, line by line.
func (s *State) Diff(profile, id string) (string, error) {
	p, err := s.get(profile, id)
	if err != nil {
		return "", err
	}
	from, _ := s.lib.ByHash(profile, p.FromHash)
	to, _ := s.lib.ByHash(profile, p.ToHash)
	return diff(from.Text, to.Text), nil
}

func (s *State) undecided(profile, id, shown, by string) (Proposal, error) {
	p, err := s.get(profile, id)
	switch {
	case err != nil:
		return p, err
	case skill.Person(by) != nil:
		return p, skill.Person(by)
	case p.Status != StatusDraft && p.Status != StatusEvaluated:
		return p, fmt.Errorf("the proposal is already %s", p.Status)
	case shown != p.Hash:
		return p, errors.New("that is not the proposal as it is now; look at it again")
	}
	return p, nil
}

func (s *State) adoptable(p Proposal) error {
	if p.Status != StatusEvaluated {
		return errors.New("it has not been evaluated yet")
	}
	if r := s.evals[p.Evaluation].report(); len(r.Killed) > 0 {
		return errors.New("it failed the criterion set before the evaluation: " + strings.Join(r.Killed, "; "))
	}
	return nil
}

// Approve makes the event by which a person adopts a draft. shown is the Hash of
// the proposal they were looking at; by comes from the sign-in, never from a model.
func (s *State) Approve(profile, id, shown, by, why string) (core.Event, error) {
	p, err := s.undecided(profile, id, shown, by)
	if err == nil {
		err = s.adoptable(p)
	}
	if err != nil {
		return core.Event{}, err
	}
	if cur, _ := s.lib.Current(profile, p.Skill); cur.Hash != p.FromHash {
		return core.Event{}, fmt.Errorf("%s has changed since: it was compared with %q and %q is in use now", p.Skill, p.From, cur.Version)
	}
	ev, err := s.lib.PinProposal(profile, p.Skill+"@"+p.To, skill.Pinned{By: by, Why: why, Proposal: id, ProposalHash: shown})
	return s.checked(ev, err)
}

// AdoptUntried adopts a draft with no blind trial: a person who saw the diff
// in the UI, or the host under that person's standing trusted scope (why says
// which, and names the drafting task). A started trial still decides. The
// proposal, its evidence tasks and this decision stay in the log, and
// Rollback undoes it; that visibility is the guardrail, not a queue.
func (s *State) AdoptUntried(profile, id, shown, by, why string) (core.Event, error) {
	p, err := s.undecided(profile, id, shown, by)
	if err != nil {
		return core.Event{}, err
	}
	if cur, _ := s.lib.Current(profile, p.Skill); cur.Hash != p.FromHash {
		return core.Event{}, fmt.Errorf("%s has changed since: it was compared with %q and %q is in use now", p.Skill, p.From, cur.Version)
	}
	ev, err := s.lib.PinProposal(profile, p.Skill+"@"+p.To, skill.Pinned{By: by, Why: why, Proposal: id, ProposalHash: shown, Untried: true})
	return s.checked(ev, err)
}

// ProposalOf finds the open proposal for a draft hash, so a host that just
// proposed can adopt or report it without guessing its id.
func (s *State) ProposalOf(profile, toHash string) (Proposal, bool) {
	for _, p := range s.Proposals(profile) {
		if p.ToHash == toHash && (p.Status == StatusDraft || p.Status == StatusEvaluated) {
			return p, true
		}
	}
	return Proposal{}, false
}

func (s *State) Reject(profile, id, shown, by, why string) (core.Event, error) {
	return s.checked(event(profile, EvRejected, Rejected{id, shown, by, why}), nil)
}

func (s *State) checked(ev core.Event, err error) (core.Event, error) {
	if err == nil {
		_, err = s.step(ev)
	}
	if err != nil {
		return core.Event{}, err
	}
	return ev, nil
}

// Rollback goes back to the version before an adopted proposal, or retires a skill
// that had none.
func (s *State) Rollback(profile, id, by, why string) (core.Event, error) {
	p, err := s.get(profile, id)
	if err != nil {
		return core.Event{}, err
	}
	if p.From == "" {
		return s.checked(s.lib.Retire(profile, p.Skill+"@"+p.To, by, why, id))
	}
	return s.checked(s.lib.PinProposal(profile, p.Skill+"@"+p.From, skill.Pinned{By: by, Why: why, Proposal: id, Rollback: true}))
}

func (s *State) rolledBack(profile, id, to, by, why string) (func(), error) {
	p, err := s.get(profile, id)
	switch {
	case err != nil:
		return nil, err
	case skill.Person(by) != nil:
		return nil, skill.Person(by)
	case p.Status != StatusApproved:
		return nil, fmt.Errorf("the proposal is %s, so there is nothing to roll back", p.Status)
	case to != p.FromHash:
		return nil, errors.New("that is not the version before this proposal")
	}
	return s.decide(p, StatusRolledBack, by, why), nil
}

// Watch compares an adopted version's real tasks with those of the one before.
type Watch struct {
	Before, After skill.Tally
	P             float64
	Regressed     bool
	Plain         string
}

func (s *State) Watch(profile, id string) (Watch, error) {
	p, err := s.get(profile, id)
	if err != nil {
		return Watch{}, err
	}
	if p.Status != StatusApproved {
		return Watch{}, fmt.Errorf("the proposal is %s, not in use", p.Status)
	}
	w := Watch{After: s.lib.Runs(profile, p.ToHash), P: 1}
	if p.FromHash != "" {
		w.Before = s.lib.Runs(profile, p.FromHash)
	}
	got := fmt.Sprintf("%s passed %d of %d real tasks", p.To, w.After.Passed, w.After.Runs)
	if w.Before.Runs == 0 || w.After.Runs == 0 {
		w.Plain = got + "; there is nothing to compare it with yet."
		return w, nil
	}
	w.P = exact([]table{{w.Before.Runs, w.Before.Passed, w.After.Runs, w.After.Passed}})
	worse := w.After.Passed*w.Before.Runs < w.Before.Passed*w.After.Runs
	w.Regressed = worse && w.P < significant
	got += fmt.Sprintf(", %s passed %d of %d", p.From, w.Before.Passed, w.Before.Runs)
	switch {
	case w.Regressed:
		w.Plain = got + fmt.Sprintf(". It does worse (p = %.3f); consider rolling back.", w.P)
	case worse:
		w.Plain = got + fmt.Sprintf(". That is lower, but could be chance (p = %.3f).", w.P)
	default:
		w.Plain = got + ". No sign of a regression."
	}
	return w, nil
}

func newSeed() string {
	b := make([]byte, 16)
	rand.Read(b) // never fails
	return hex.EncodeToString(b)
}

// diff is a plain line diff. Past a size where the exact one gets slow it shows
// everything as replaced.
func diff(a, b string) string {
	x, y := lines(a), lines(b)
	n, m := len(x), len(y)
	var out strings.Builder
	put := func(mark, l string) { out.WriteString(mark + l + "\n") }
	if n*m > 4<<20 {
		for _, l := range x {
			put("-", l)
		}
		for _, l := range y {
			put("+", l)
		}
		return out.String()
	}
	common := make([][]int32, n+1) // longest common tail from i, j
	for i := range common {
		common[i] = make([]int32, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if x[i] == y[j] {
				common[i][j] = common[i+1][j+1] + 1
			} else {
				common[i][j] = max(common[i+1][j], common[i][j+1])
			}
		}
	}
	for i, j := 0, 0; i < n || j < m; {
		switch {
		case i < n && j < m && x[i] == y[j]:
			put(" ", x[i])
			i, j = i+1, j+1
		case i < n && (j == m || common[i+1][j] >= common[i][j+1]):
			put("-", x[i])
			i++
		default:
			put("+", y[j])
			j++
		}
	}
	return out.String()
}

func lines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}
