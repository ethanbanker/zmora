package skill

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"zmora/internal/core"
)

const (
	EvRecorded = "skill.recorded" // a version's full text entered the library
	EvPinned   = "skill.pinned"   // a person chose the current version: adoption or rollback
	EvRetired  = "skill.retired"
	EvAttached = "skill.attached" // task event: exactly what this task was given
	EvReused   = "skill.reused"   // a task read a skill for itself mid-task (skill_list)
)

// Reused is one mid-task read of a skill: reuse the brief did not name.
// Task is in the payload, not the event's task id: core folds task events
// itself and does not know this kind. How says what read it.
type Reused struct {
	Task string `json:"task"`
	Pin
	How string `json:"how,omitempty"`
}

// Shared is the namespace every profile can read. A profile must not be able to
// have this name.
const Shared = "@shared"

type Recorded struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Hash    string `json:"hash"`
	Author  string `json:"author"`
	Text    string `json:"text"`
}

// Pinned makes a version current. Proposal is set when it came from a proposal;
// ProposalHash is what the person was looking at.
type Pinned struct {
	Name         string `json:"name"`
	Version      string `json:"version"`
	Hash         string `json:"hash"`
	By           string `json:"by"`
	Why          string `json:"why,omitempty"`
	Proposal     string `json:"proposal,omitempty"`
	ProposalHash string `json:"proposal_hash,omitempty"`
	Rollback     bool   `json:"rollback,omitempty"`
	// Untried: adopted without a blind trial, by a person's own decision in
	// the UI or under their standing trusted scope. The host sets it, never a
	// model; the proposal and its evidence stay in the log either way.
	Untried bool `json:"untried,omitempty"`
}

type RetiredBy struct {
	Name     string `json:"name"`
	Version  string `json:"version"`
	Hash     string `json:"hash"`
	By       string `json:"by"`
	Why      string `json:"why,omitempty"`
	Proposal string `json:"proposal,omitempty"`
}

// Pin says which text a task ran, and what it cost in context.
type Pin struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Hash    string `json:"hash"`
	Bytes   int    `json:"bytes"`
	Tokens  int    `json:"tokens"` // approximate: a quarter of the bytes
}

type Attached struct {
	Skills []Pin `json:"skills"`
}

// Entry is a version as the library knows it. Status starts as the file says and
// changes only by event.
type Entry struct {
	Skill
	Profile string
	Status  string
	TS      string
	Current bool
}

// Tally counts ended tasks. One that a person killed says nothing about the skill
// and is left out.
type Tally struct{ Runs, Passed int }

type run struct {
	profile string
	hashes  []string
	reused  []Pin // read mid-task, not pinned by the brief; compaction carries these
	outcome string
}

type version struct{ profile, name, version string }

// Library is the fold of skill events. It is not safe for concurrent use: the
// host holds one lock from making an event until Apply has seen it.
type Library struct {
	entries map[version]Entry
	pins    map[[2]string]string // profile, name -> hash
	runs    map[string]run       // by task
}

func NewLibrary() *Library {
	return &Library{map[version]Entry{}, map[[2]string]string{}, map[string]run{}}
}

func decode[T any](ev core.Event) (T, error) {
	var p T
	err := json.Unmarshal(ev.Payload, &p)
	return p, err
}

func event(profile, typ string, p any) core.Event {
	b, _ := json.Marshal(p)
	return core.Event{Profile: profile, Type: typ, Payload: b}
}

// Apply folds one event. It rejects what the library does not allow; the host must
// not persist an event Apply rejects. Events of other packages are ignored.
func (l *Library) Apply(ev core.Event) error {
	do, err := l.step(ev)
	if err != nil {
		return fmt.Errorf("event %s: %w", ev.Type, err)
	}
	do()
	return nil
}

// step checks an event without changing anything and returns the change, so what
// makes events and what folds them share one set of rules.
func (l *Library) step(ev core.Event) (func(), error) {
	nothing := func() {}
	switch ev.Type {
	case EvRecorded:
		p, err := decode[Recorded](ev)
		if err != nil {
			return nil, err
		}
		s, err := Parse(p.Text)
		if err != nil {
			return nil, err
		}
		if ev.Profile == "" || s.Hash != p.Hash || s.Name != p.Name || s.Version != p.Version {
			return nil, errors.New("the record does not match its text")
		}
		k := version{ev.Profile, s.Name, s.Version}
		if old, ok := l.entries[k]; ok {
			return nil, fmt.Errorf("%s already exists with hash %.12s; a changed text needs a new version", s.Ref(), old.Hash)
		}
		return func() { l.entries[k] = Entry{Skill: s, Profile: ev.Profile, Status: s.Status, TS: ev.TS} }, nil

	case EvPinned:
		p, err := decode[Pinned](ev)
		if err != nil {
			return nil, err
		}
		k, e, err := l.named(ev.Profile, p.Name, p.Version, p.Hash)
		if err != nil {
			return nil, err
		}
		if err := Person(p.By); err != nil {
			return nil, err
		}
		if e.Status == Draft && (p.Proposal == "" || p.ProposalHash == "") {
			return nil, fmt.Errorf("%s is a draft; it becomes current only through an approved proposal", e.Ref())
		}
		if e.Status != Active && e.Profile != ev.Profile {
			return nil, fmt.Errorf("%s is shared and %s; only its owner can change that", e.Ref(), e.Status)
		}
		return func() {
			if e.Profile == ev.Profile {
				e.Status = Active
				l.entries[k] = e
			}
			l.pins[[2]string{ev.Profile, p.Name}] = p.Hash
		}, nil

	case EvRetired:
		p, err := decode[RetiredBy](ev)
		if err != nil {
			return nil, err
		}
		k, e, err := l.named(ev.Profile, p.Name, p.Version, p.Hash)
		if err != nil {
			return nil, err
		}
		if err := Person(p.By); err != nil {
			return nil, err
		}
		if e.Profile != ev.Profile {
			return nil, fmt.Errorf("%s is shared; only its owner can retire it", e.Ref())
		}
		return func() {
			e.Status = Retired
			l.entries[k] = e
			if pin := [2]string{ev.Profile, p.Name}; l.pins[pin] == p.Hash {
				delete(l.pins, pin)
			}
		}, nil

	case EvAttached:
		p, err := decode[Attached](ev)
		if err != nil {
			return nil, err
		}
		if _, dup := l.runs[ev.TaskID]; dup || ev.TaskID == "" {
			return nil, errors.New("a task gets its skills once")
		}
		r := run{profile: ev.Profile}
		for _, s := range p.Skills {
			_, e, err := l.named(ev.Profile, s.Name, s.Version, s.Hash)
			if err != nil {
				return nil, err
			}
			if e.Status != Active {
				return nil, fmt.Errorf("%s is %s", e.Ref(), e.Status)
			}
			r.hashes = append(r.hashes, s.Hash)
		}
		return func() { l.runs[ev.TaskID] = r }, nil

	case EvReused:
		p, err := decode[Reused](ev)
		if err != nil {
			return nil, err
		}
		if p.Task == "" {
			return nil, errors.New("a reuse names its task")
		}
		_, e, err := l.named(ev.Profile, p.Name, p.Version, p.Hash)
		if err != nil {
			return nil, err
		}
		if e.Status != Active {
			return nil, fmt.Errorf("%s is %s", e.Ref(), e.Status)
		}
		r, had := l.runs[p.Task]
		if had && r.profile != ev.Profile {
			return nil, errors.New("that task is another profile's")
		}
		return func() {
			r.profile = ev.Profile
			if !slices.Contains(r.hashes, p.Hash) {
				r.hashes = append(r.hashes, p.Hash)
				r.reused = append(r.reused, p.Pin)
			}
			l.runs[p.Task] = r
		}, nil

	case core.EvTaskCompacted:
		p, err := decode[core.Compacted](ev)
		if err != nil {
			return nil, err
		}
		r, ok := l.runs[ev.TaskID]
		if !ok {
			return nothing, nil
		}
		r.outcome = p.Outcome
		return func() { l.runs[ev.TaskID] = r }, nil

	case core.EvTaskCompleted, core.EvTaskFailed, core.EvTaskKilled, core.EvTaskBlocked, core.EvBudgetExceeded,
		core.EvTaskEscalated, core.EvTaskResolved:
		r, ok := l.runs[ev.TaskID]
		if !ok {
			return nothing, nil
		}
		r.outcome = map[string]string{core.EvTaskCompleted: Passed, core.EvTaskFailed: Failed,
			core.EvTaskBlocked: Failed, core.EvBudgetExceeded: Failed}[ev.Type] // the rest are not outcomes
		return func() { l.runs[ev.TaskID] = r }, nil
	}
	return nothing, nil
}

// Outcome is how a task counts for the skills it was given, if it does.
func (l *Library) Outcome(task string) string { return l.runs[task].outcome }

// Used says whether a task already counts for a version, pinned or read, so
// reading it again does not log a second reuse.
func (l *Library) Used(task, hash string) bool {
	return slices.Contains(l.runs[task].hashes, hash)
}

// ReusedPins are the skills a task read for itself, for its compaction
// summary: its brief pins are already in its spec, these are not.
func (l *Library) ReusedPins(task string) []Pin {
	return slices.Clone(l.runs[task].reused)
}

// Reuse is the event that counts a task's mid-task read of the current
// version of a skill toward its tally, outcome and all.
func (l *Library) Reuse(profile, task string, e Entry, how string) (core.Event, error) {
	ev := event(profile, EvReused, Reused{Task: task, Pin: Pin{Name: e.Name, Version: e.Version, Hash: e.Hash}, How: how})
	_, err := l.step(ev)
	return ev, err
}

// Person refuses a decision without a name or by an agent. It is the last line:
// the host passes the name of whoever is signed in, never one from a model.
func Person(by string) error {
	if by = strings.TrimSpace(by); by == "" || strings.HasPrefix(strings.ToLower(by), "agent:") {
		return errors.New("only a person can decide this")
	}
	return nil
}

func (l *Library) named(profile, name, ver, hash string) (version, Entry, error) {
	k, e, ok := l.find(profile, name, ver)
	if !ok || e.Hash != hash {
		return k, e, fmt.Errorf("the library has no %s@%s with hash %.12s", name, ver, hash)
	}
	return k, e, nil
}

// find is the only way to a version by name: a profile's own first, then shared.
func (l *Library) find(profile, name, ver string) (version, Entry, bool) {
	for _, p := range []string{profile, Shared} {
		k := version{p, name, ver}
		if e, ok := l.entries[k]; ok && profile != "" {
			return k, e, true
		}
	}
	return version{}, Entry{}, false
}

// List returns every version a profile can see, by name, newest first.
func (l *Library) List(profile string) []Entry {
	var out []Entry
	for _, e := range l.entries {
		if profile != "" && (e.Profile == profile || e.Profile == Shared) {
			cur, ok := l.Current(profile, e.Name)
			e.Current = ok && cur.Hash == e.Hash && cur.Profile == e.Profile
			out = append(out, e)
		}
	}
	slices.SortFunc(out, func(a, b Entry) int {
		if c := strings.Compare(a.Name, b.Name); c != 0 {
			return c
		}
		if c := slices.Compare(parts(b.Version), parts(a.Version)); c != 0 {
			return c
		}
		return strings.Compare(a.Profile+a.Version, b.Profile+b.Version)
	})
	return out
}

// ByHash finds the exact text a task ran, also when it is retired or its file is
// gone.
func (l *Library) ByHash(profile, hash string) (Entry, bool) {
	for _, e := range l.List(profile) {
		if e.Hash == hash {
			return e, true
		}
	}
	return Entry{}, false
}

// Current is the version to use when nobody names one: the pinned one, or else the
// newest active one, a profile's own before shared.
func (l *Library) Current(profile, name string) (Entry, bool) {
	var best Entry
	for _, p := range []string{profile, Shared} {
		pin := l.pins[[2]string{profile, name}]
		for k, e := range l.entries {
			if profile == "" || k.profile != p || k.name != name || e.Status != Active {
				continue
			}
			if e.Hash == pin {
				e.Current = true
				return e, true
			}
			if best.Name == "" || (best.Profile == p && Newer(e.Version, best.Version)) {
				best = e
			}
		}
	}
	best.Current = best.Name != ""
	return best, best.Name != ""
}

// Runs counts a profile's own ended tasks that used a version.
func (l *Library) Runs(profile, hash string) Tally {
	var t Tally
	for _, r := range l.runs {
		if r.profile == profile && r.outcome != "" && slices.Contains(r.hashes, hash) {
			t.Runs++
			t.Passed += btoi(r.outcome == Passed)
		}
	}
	return t
}

// Pin makes an active or retired version current. Drafts need a proposal; see
// package learn.
func (l *Library) Pin(profile, ref, by, why string) (core.Event, error) {
	return l.PinProposal(profile, ref, Pinned{By: by, Why: why})
}

// PinProposal is Pin on behalf of a proposal; p carries everything but the version.
func (l *Library) PinProposal(profile, ref string, p Pinned) (core.Event, error) {
	e, err := l.ref(profile, ref)
	if err != nil {
		return core.Event{}, err
	}
	p.Name, p.Version, p.Hash = e.Name, e.Version, e.Hash
	ev := event(profile, EvPinned, p)
	_, err = l.step(ev)
	return ev, err
}

func (l *Library) Retire(profile, ref string, by, why, proposal string) (core.Event, error) {
	e, err := l.ref(profile, ref)
	if err != nil {
		return core.Event{}, err
	}
	ev := event(profile, EvRetired, RetiredBy{e.Name, e.Version, e.Hash, by, why, proposal})
	_, err = l.step(ev)
	return ev, err
}

func (l *Library) ref(profile, ref string) (Entry, error) {
	name, ver, ok := strings.Cut(ref, "@")
	if !ok || ver == "" {
		return Entry{}, fmt.Errorf("%s: say which version, like %s@1.0.0", ref, name)
	}
	_, e, ok := l.find(profile, name, ver)
	if !ok {
		return Entry{}, fmt.Errorf("%s: there is no such skill", ref)
	}
	return e, nil
}

// Record is the event that adds a text to a profile's library.
func (l *Library) Record(profile, text string) (core.Event, error) {
	s, err := Parse(text)
	if err != nil {
		return core.Event{}, err
	}
	ev := event(profile, EvRecorded, Recorded{s.Name, s.Version, s.Hash, s.Author, text})
	_, err = l.step(ev)
	return ev, err
}

// Sync compares scanned files with the library. New versions become events. A
// changed text under a known version is a problem, and the recorded text stays in
// use. A missing file changes nothing: an unmounted folder must not empty the
// library; retire a skill to stop its use.
func (l *Library) Sync(profile string, files []File) ([]core.Event, []Problem) {
	var evs []core.Event
	var bad []Problem
	next := &Library{maps.Clone(l.entries), l.pins, l.runs}
	from := map[string]string{}
	for _, f := range files {
		s, err := Parse(f.Text)
		if err != nil {
			bad = append(bad, Problem{f.Path, err.Error()})
			continue
		}
		if first, dup := from[s.Ref()]; dup {
			bad = append(bad, Problem{f.Path, fmt.Sprintf("%s is already defined by %s", s.Ref(), first)})
			continue
		}
		from[s.Ref()] = f.Path
		if e, ok := next.entries[version{profile, s.Name, s.Version}]; ok && e.Hash == s.Hash {
			continue
		}
		ev, err := next.Record(profile, f.Text)
		if err == nil {
			err = next.Apply(ev)
		}
		if err != nil {
			bad = append(bad, Problem{f.Path, err.Error()})
			continue
		}
		evs = append(evs, ev)
	}
	return evs, bad
}
