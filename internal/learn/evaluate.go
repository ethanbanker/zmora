package learn

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"zmora/internal/core"
	"zmora/internal/skill"
)

// Case is one task with a known answer.
type Case struct {
	Name   string    `json:"name"`
	Spec   core.Spec `json:"spec"`
	Expect string    `json:"expect"`         // how to tell success; only the judge sees it
	From   string    `json:"from,omitempty"` // the real task it was taken from
	By     string    `json:"by"`
}

// CaseAdded is the only thing that can happen to a task set. Head chains the hashes
// of all its cases, so any other history has another head.
type CaseAdded struct {
	Set  string          `json:"set"`
	Case json.RawMessage `json:"case"`
	Prev string          `json:"prev,omitempty"`
	Head string          `json:"head"`
}

type Set struct {
	Name  string
	Head  string
	Cases []Case
}

type setKey struct{ profile, name string }

func headAfter(prev string, c json.RawMessage) string { return hash(prev, string(c)) }

func (s *State) Set(profile, name string) (Set, bool) {
	x, ok := s.sets[setKey{profile, name}]
	x.Cases = slices.Clone(x.Cases)
	return x, ok
}

// AddCase makes the event that adds a case. There is no way to change or remove one.
func (s *State) AddCase(profile, set string, c Case) (core.Event, error) {
	c.Spec = core.Normalize(c.Spec)
	bad := core.Validate(c.Spec, true)
	if slices.Contains(c.Spec.Capabilities, core.ClassExternalWrite) {
		bad = append(bad, "capabilities: a case is run many times and must not write anywhere outside")
	}
	if len(bad) > 0 {
		return core.Event{}, errors.New(strings.Join(bad, "; "))
	}
	raw := js(c)
	prev := s.sets[setKey{profile, set}].Head
	return s.checked(event(profile, EvCaseAdded, CaseAdded{set, raw, prev, headAfter(prev, raw)}), nil)
}

func (s *State) caseAdded(ev core.Event) (func(), error) {
	p, err := decode[CaseAdded](ev)
	if err != nil {
		return nil, err
	}
	var c Case
	if err := json.Unmarshal(p.Case, &c); err != nil {
		return nil, err
	}
	k := setKey{ev.Profile, p.Set}
	old := s.sets[k]
	switch {
	case p.Set == "" || c.Name == "" || c.By == "" || strings.TrimSpace(c.Expect) == "":
		return nil, errors.New("a case needs a set, a name, an author and what to expect")
	case p.Prev != old.Head || p.Head != headAfter(p.Prev, p.Case):
		return nil, errors.New("it does not continue the task set as it is; cases can only be added")
	case slices.ContainsFunc(old.Cases, func(x Case) bool { return x.Name == c.Name }):
		return nil, fmt.Errorf("case %s exists and cannot be replaced", c.Name)
	}
	return func() { s.sets[k] = Set{p.Set, p.Head, append(slices.Clone(old.Cases), c)} }, nil
}

// Kill is the criterion under which a draft is dropped. It is part of the event that
// starts an evaluation, and there is one evaluation per proposal, so it can be
// neither changed afterwards nor tried again until it passes.
type Kill struct {
	MinPassRate  float64 `json:"min_pass_rate"`            // the draft must reach at least this
	MaxDrop      float64 `json:"max_drop"`                 // and be at most this far below the old one
	MaxCostRatio float64 `json:"max_cost_ratio,omitempty"` // mean cost against the old one; 0 is no limit
}

func (k Kill) String() string {
	out := fmt.Sprintf("dropped if it passes under %.0f%% or more than %.0f points below the version in use", 100*k.MinPassRate, 100*k.MaxDrop)
	if k.MaxCostRatio > 0 {
		out += fmt.Sprintf(", or costs over %.1f times as much", k.MaxCostRatio)
	}
	return out
}

type Started struct {
	Proposal string `json:"proposal"`
	Set      string `json:"set"`
	Head     string `json:"head"`
	Runs     int    `json:"runs"` // per case and version
	Kill     Kill   `json:"kill"`
	By       string `json:"by"`
	// Seed decides order, labels and which label is which version. The host must not
	// show it to a runner or judge.
	Seed string `json:"seed"`
}

// AttemptFinished is one result, under its label only.
type AttemptFinished struct {
	Evaluation string  `json:"evaluation"`
	Label      string  `json:"label"`
	Passed     bool    `json:"passed"`
	WallMS     int64   `json:"wall_ms"`
	CostUSD    float64 `json:"cost_usd"`
	Evidence   string  `json:"evidence,omitempty"`
}

type slot struct {
	label string
	kase  int
	draft bool
}

type evaluation struct {
	id       string
	started  Started
	proposal Proposal
	cases    []Case
	order    []slot
	done     map[string]AttemptFinished
}

// plan spreads the attempts: order and labels follow from the seed and say nothing
// about the version.
func plan(seed string, cases, runs int) []slot {
	var out []slot
	for c := range cases {
		for r := range runs {
			for v, draft := range []bool{false, true} {
				out = append(out, slot{hash(seed, "label", fmt.Sprint(c, r, v))[:12], c, draft})
			}
		}
	}
	// Sorting by an unrelated hash is a shuffle that is the same on every machine.
	key := func(x slot) string { return hash(seed, "order", x.label) }
	slices.SortFunc(out, func(a, b slot) int { return strings.Compare(key(a), key(b)) })
	return out
}

// Start makes the event that fixes everything about an evaluation before its first
// run. by is the person who set the criterion, also when a schedule starts it.
func (s *State) Start(profile, proposal, set string, runs int, kill Kill, by string) (core.Event, error) {
	return s.checked(event(profile, EvStarted, Started{proposal, set, s.sets[setKey{profile, set}].Head, runs, kill, by, newSeed()}), nil)
}

func (s *State) started(ev core.Event) (func(), error) {
	p, err := decode[Started](ev)
	if err != nil {
		return nil, err
	}
	pr, err := s.get(ev.Profile, p.Proposal)
	if err != nil {
		return nil, err
	}
	set := s.sets[setKey{ev.Profile, p.Set}]
	rate := func(x float64) bool { return x >= 0 && x <= 1 }
	switch {
	case skill.Person(p.By) != nil:
		return nil, skill.Person(p.By)
	case pr.Evaluation != "":
		return nil, errors.New("it has its evaluation; the criterion is fixed and there is no second try")
	case pr.Status != StatusDraft:
		return nil, fmt.Errorf("the proposal is already %s", pr.Status)
	case len(set.Cases) == 0:
		return nil, fmt.Errorf("task set %q is empty", p.Set)
	case p.Head != set.Head:
		return nil, errors.New("the task set has grown since")
	case p.Runs < 1 || p.Runs > maxPerCase || 2*p.Runs*len(set.Cases) > MaxAttempts:
		return nil, fmt.Errorf("runs must be 1 to %d per case and at most %d in all", maxPerCase, MaxAttempts)
	case !rate(p.Kill.MinPassRate) || !rate(p.Kill.MaxDrop) || !(p.Kill.MaxCostRatio >= 0):
		return nil, errors.New("the kill criterion needs rates from 0 to 1")
	case len(p.Seed) != 32:
		return nil, errors.New("no seed")
	}
	e := &evaluation{eventID("e_", ev), p, pr, set.Cases, plan(p.Seed, len(set.Cases), p.Runs), map[string]AttemptFinished{}}
	return func() {
		s.evals[e.id] = e
		x := s.proposals[pr.ID]
		x.Evaluation = e.id
		s.proposals[pr.ID] = x
	}, nil
}

func (s *State) attempt(ev core.Event) (func(), error) {
	p, err := decode[AttemptFinished](ev)
	if err != nil {
		return nil, err
	}
	e := s.evals[p.Evaluation]
	if e == nil || e.proposal.Profile != ev.Profile {
		return nil, fmt.Errorf("%s has no evaluation %q", ev.Profile, p.Evaluation)
	}
	_, again := e.done[p.Label]
	switch now := s.proposals[e.proposal.ID].Status; {
	case now != StatusDraft:
		return nil, fmt.Errorf("the proposal is already %s", now)
	case again || !slices.ContainsFunc(e.order, func(x slot) bool { return x.label == p.Label }):
		return nil, fmt.Errorf("no result is due for %q", p.Label)
	case p.WallMS < 0 || !(p.CostUSD >= 0):
		return nil, errors.New("time and cost cannot be negative")
	}
	return func() { e.done[p.Label] = p }, nil
}

// Attempt is all a runner gets. It does not say which version it carries, or that
// there are two.
type Attempt struct {
	Label string
	Spec  core.Spec
	Skill string // text for the brief; empty when the baseline is no skill at all
}

type Output struct {
	Text     string
	Evidence string // where the full record is; not shown to the judge
	CostUSD  float64
	Failed   bool // it ended without a result
}

// Question is all a judge gets: no label, skill, time or cost.
type Question struct {
	Spec   core.Spec
	Expect string
	Text   string
}

// Runner does one attempt in a throwaway workspace. An error means the attempt could
// not be made and stops the trial; a task that fails is an Output.
type Runner interface {
	Run(context.Context, Attempt) (Output, error)
}

type Judge interface {
	Passed(context.Context, Question) (bool, error)
}

// Trial is the part of an evaluation still to be run, without anything that tells
// the versions apart.
type Trial struct {
	id, profile string
	attempts    []Attempt
	expect      []string
}

func (t Trial) Left() int { return len(t.attempts) }

// Trial returns what is left to run, so a stopped evaluation carries on.
func (s *State) Trial(profile, proposal string) (Trial, error) {
	p, err := s.get(profile, proposal)
	if err != nil {
		return Trial{}, err
	}
	e := s.evals[p.Evaluation]
	if e == nil {
		return Trial{}, errors.New("the evaluation has not been started")
	}
	t := Trial{id: e.id, profile: profile}
	if p.Status != StatusDraft {
		return t, nil
	}
	text := map[bool]string{}
	for draft, h := range map[bool]string{false: p.FromHash, true: p.ToHash} {
		if h == "" {
			continue
		}
		x, ok := s.lib.ByHash(profile, h)
		if !ok {
			return Trial{}, fmt.Errorf("the library lost %s", h)
		}
		// Not ForBrief: that names the version.
		text[draft] = fmt.Sprintf("<skill name=%q>\n%s\n</skill>\n", x.Name, strings.TrimSpace(x.Body))
	}
	for _, x := range e.order {
		if _, ok := e.done[x.label]; !ok {
			t.attempts = append(t.attempts, Attempt{x.label, e.cases[x.kase].Spec, text[x.draft]})
			t.expect = append(t.expect, e.cases[x.kase].Expect)
		}
	}
	return t, nil
}

// Run makes the attempts, width at a time, and hands each result to emit, one call
// at a time. emit appends and applies it. The first error stops the rest.
func (t Trial) Run(ctx context.Context, r Runner, j Judge, width int, emit func(core.Event) error) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var wg sync.WaitGroup
	var mu sync.Mutex
	next := make(chan int)
	one := func(i int) error {
		a := t.attempts[i]
		start := time.Now()
		out, err := r.Run(ctx, a)
		wall := time.Since(start)
		if err != nil {
			return fmt.Errorf("attempt %s: %w", a.Label, err)
		}
		ok := false
		if !out.Failed {
			if ok, err = j.Passed(ctx, Question{a.Spec, t.expect[i], out.Text}); err != nil {
				return fmt.Errorf("judging %s: %w", a.Label, err)
			}
		}
		mu.Lock()
		defer mu.Unlock()
		return emit(event(t.profile, EvAttempt, AttemptFinished{t.id, a.Label, ok, wall.Milliseconds(), out.CostUSD, clip(out.Evidence)}))
	}
	for range min(max(width, 1), max(len(t.attempts), 1)) {
		wg.Go(func() {
			for i := range next {
				if err := one(i); err != nil {
					cancel(err)
				}
			}
		})
	}
feed:
	for i := range t.attempts {
		select {
		case next <- i:
		case <-ctx.Done():
			break feed
		}
	}
	close(next)
	wg.Wait()
	return context.Cause(ctx)
}

type Stat struct{ Mean, SD float64 }

type Side struct {
	Runs, Passed int
	RateSE       float64 // standard error of the pass rate
	WallMS, Cost Stat
}

func (x Side) Rate() float64 {
	if x.Runs == 0 {
		return 0
	}
	return float64(x.Passed) / float64(x.Runs)
}

func (x Side) String() string { return fmt.Sprintf("%d/%d", x.Passed, x.Runs) }

type Report struct {
	Left     int // attempts still missing; nothing below is final before 0
	Old, New Side
	Kill     Kill
	Killed   []string // which parts of the criterion it failed
	P        float64
	Clear    bool // the difference is more than chance explains
	// ByAuthor counts cases that came from the author of the draft.
	Cases, ByAuthor int
	Plain           string
}

// Report gives the numbers. Before the last attempt it says only how many are left,
// so nobody can stop at a good moment.
func (s *State) Report(profile, proposal string) (Report, error) {
	p, err := s.get(profile, proposal)
	if err != nil {
		return Report{}, err
	}
	e := s.evals[p.Evaluation]
	if e == nil {
		return Report{}, errors.New("the evaluation has not been started")
	}
	return e.report(), nil
}

const significant = 0.05

func (e *evaluation) report() Report {
	r := Report{Left: len(e.order) - len(e.done), Kill: e.started.Kill, Cases: len(e.cases), P: 1}
	for _, c := range e.cases {
		if c.By == e.proposal.Author {
			r.ByAuthor++
		}
	}
	if r.Left > 0 {
		r.Plain = fmt.Sprintf("%d of %d runs done.", len(e.done), len(e.order))
		return r
	}
	tables, perfect := make([]table, len(e.cases)), make([]table, len(e.cases))
	var wall, cost [2][]float64
	for _, x := range e.order {
		a, t := e.done[x.label], &tables[x.kase]
		side, v := &r.Old, 0
		n, k := &t.n1, &t.k1
		if x.draft {
			side, v, n, k = &r.New, 1, &t.n2, &t.k2
		}
		side.Runs++
		*n++
		if a.Passed {
			side.Passed++
			*k++
		}
		wall[v], cost[v] = append(wall[v], float64(a.WallMS)), append(cost[v], a.CostUSD)
	}
	for v, side := range []*Side{&r.Old, &r.New} {
		side.WallMS, side.Cost = stat(wall[v]), stat(cost[v])
		side.RateSE = math.Sqrt(side.Rate() * (1 - side.Rate()) / float64(side.Runs))
	}
	r.P = exact(tables)
	r.Clear = r.P < significant

	const eps = 1e-9
	if r.New.Rate() < r.Kill.MinPassRate-eps {
		r.Killed = append(r.Killed, fmt.Sprintf("it passed %s, under %.0f%%", r.New, 100*r.Kill.MinPassRate))
	}
	if r.Old.Rate()-r.New.Rate() > r.Kill.MaxDrop+eps {
		r.Killed = append(r.Killed, fmt.Sprintf("it passed %s against %s, more than %.0f points lower", r.New, r.Old, 100*r.Kill.MaxDrop))
	}
	if m := r.Kill.MaxCostRatio; m > 0 && r.New.Cost.Mean > m*r.Old.Cost.Mean+eps {
		r.Killed = append(r.Killed, fmt.Sprintf("it costs $%.4f a run against $%.4f, over %.1f times as much", r.New.Cost.Mean, r.Old.Cost.Mean, m))
	}

	for i, t := range tables {
		perfect[i] = table{t.n1, 0, t.n2, t.n2}
	}
	r.Plain = fmt.Sprintf("The draft passed %s, the version in use %s. ", r.New, r.Old)
	switch {
	case exact(perfect) >= significant:
		r.Plain += "The sample is too small to tell: with this few runs even a perfect result could be chance."
	case !r.Clear:
		r.Plain += fmt.Sprintf("The sample is too small to tell them apart: a difference like this comes up by chance %.0f%% of the time.", 100*r.P)
	case r.New.Rate() > r.Old.Rate():
		r.Plain += fmt.Sprintf("The draft is better on these cases (p = %.3f).", r.P)
	default:
		r.Plain += fmt.Sprintf("The draft is worse on these cases (p = %.3f).", r.P)
	}
	r.Plain += " " + TestExplained
	if r.ByAuthor > 0 {
		r.Plain += fmt.Sprintf(" The draft's own author wrote %d of the %d cases.", r.ByAuthor, r.Cases)
	}
	return r
}

func stat(xs []float64) Stat {
	var sum, sq float64
	for _, x := range xs {
		sum += x
	}
	mean := sum / float64(len(xs))
	for _, x := range xs {
		sq += (x - mean) * (x - mean)
	}
	if len(xs) < 2 {
		return Stat{mean, 0}
	}
	return Stat{mean, math.Sqrt(sq / float64(len(xs)-1))}
}
