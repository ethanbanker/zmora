package learn

import (
	"errors"
	"slices"
	"strings"

	"zmora/internal/core"
	"zmora/internal/memory"
)

const (
	EvFinding = "learn.finding" // why something keeps going wrong, and what would stop it
	EvJudged  = "learn.judged"  // what a person made of that

	FindingOpen    = "open"
	FindingDone    = "done" // the fix is in place
	FindingDropped = "dropped"
)

// Cause is a counted signal by its own key, so that later cases count too.
type Cause struct {
	Class  string `json:"class"`
	Reason string `json:"reason"`
	Tier   string `json:"tier"`
	Skill  string `json:"skill,omitempty"` // hash
}

type Finding struct {
	Task     string   `json:"task"` // that found it
	Causes   []Cause  `json:"causes"`
	Tasks    []string `json:"tasks"` // where it was counted at the time
	Count    int      `json:"count"`
	Problem  string   `json:"problem"`
	Fix      string   `json:"fix"`
	Level    string   `json:"level"`
	Enforcer string   `json:"enforcer,omitempty"`
}

type Judged struct {
	Finding string `json:"finding"`
	Status  string `json:"status"`
	By      string `json:"by"`
	Why     string `json:"why,omitempty"`
	// Enforcer is what the person says enforces it now, if it is not what was proposed.
	Enforcer string `json:"enforcer,omitempty"`
}

// Found is a finding as it stands.
type Found struct {
	Finding
	ID, TS, Profile, Status, By, Why, JudgedAt string
	// Since counts cases after the judgement, or all while it is open.
	Since      int
	SinceTasks []string
}

// Weak: nothing but words holds this rule.
func (f Found) Weak() bool { return f.Level == "skill" || f.Level == "persona" }

func (s *State) finding(ev core.Event) (func(), error) {
	p, err := decode[Finding](ev)
	if err != nil {
		return nil, err
	}
	id := eventID("w_", ev)
	if _, dup := s.findings[id]; dup {
		return nil, memory.ErrKnown
	}
	if len(p.Causes) == 0 || len(p.Tasks) == 0 || strings.TrimSpace(p.Problem) == "" || strings.TrimSpace(p.Fix) == "" || !slices.Contains(core.FixLevels, p.Level) {
		return nil, errors.New("a finding needs counted causes, a problem, a fix and its level")
	}
	for _, t := range p.Tasks {
		if !slices.ContainsFunc(p.Causes, func(c Cause) bool { return s.seen(ev.Profile, t, c.Class) }) {
			return nil, errors.New("the log has no such problem for task " + t)
		}
	}
	return func() {
		s.findings[id] = Found{Finding: p, ID: id, TS: ev.TS, Profile: ev.Profile, Status: FindingOpen}
	}, nil
}

func (s *State) judged(ev core.Event) (func(), error) {
	p, err := decode[Judged](ev)
	if err != nil {
		return nil, err
	}
	f, ok := s.findings[p.Finding]
	switch by := strings.ToLower(strings.TrimSpace(p.By)); {
	case !ok || f.Profile != ev.Profile:
		return nil, errors.New("there is no such finding")
	case by == "" || strings.HasPrefix(by, "agent:"):
		return nil, errors.New("only a person can decide this")
	case p.Status != FindingOpen && p.Status != FindingDone && p.Status != FindingDropped:
		return nil, errors.New("status must be open, done or dropped")
	}
	f.Status, f.By, f.Why, f.JudgedAt = p.Status, p.By, p.Why, ev.TS
	if p.Status == FindingOpen {
		f.JudgedAt = ""
	}
	if p.Enforcer != "" {
		f.Enforcer = p.Enforcer
	}
	return func() { s.findings[f.ID] = f }, nil
}

// Find makes the event for a finding.
func (s *State) Find(profile string, f Finding) (core.Event, error) {
	return s.checked(event(profile, EvFinding, f), nil)
}

// Judge records a person's decision. by comes from the sign-in.
func (s *State) Judge(profile string, j Judged) (core.Event, error) {
	return s.checked(event(profile, EvJudged, j), nil)
}

func (o occurrence) is(c Cause) bool {
	return o.class == c.Class && o.reason == c.Reason && o.tier == c.Tier && (c.Skill == "" && len(o.skills) == 0 || slices.Contains(o.skills, c.Skill))
}

// Findings lists a profile's, the one with the most tasks behind it first.
func (s *State) Findings(profile string) []Found {
	out := []Found{}
	for _, f := range s.findings {
		if f.Profile != profile {
			continue
		}
		for _, o := range s.signals {
			if o.profile == profile && o.ts > f.JudgedAt && slices.ContainsFunc(f.Causes, o.is) {
				f.Since++
				if !slices.Contains(f.SinceTasks, o.task) {
					f.SinceTasks = append(f.SinceTasks, o.task)
				}
			}
		}
		out = append(out, f)
	}
	slices.SortFunc(out, func(a, b Found) int {
		if a, b := a.Status == FindingOpen, b.Status == FindingOpen; a != b {
			if a {
				return -1
			}
			return 1
		}
		if d := len(b.SinceTasks) - len(a.SinceTasks); d != 0 {
			return d
		}
		return strings.Compare(b.TS+b.ID, a.TS+a.ID)
	})
	return out
}

// Unexplained is what Signals counts, without what an open finding covers already,
// and for a judged one only what happened after the judgement.
func (s *State) Unexplained(profile, since string, minTasks int) (out []Signal) {
	found := s.Findings(profile)
	for _, g := range s.Signals(profile, since, minTasks) {
		c, from, open := g.Cause(), since, false
		for _, f := range found {
			if !slices.Contains(f.Causes, c) {
				continue
			}
			open = open || f.Status == FindingOpen
			from = max(from, f.JudgedAt)
		}
		if open {
			continue
		}
		if from != since {
			g.Count, g.Tasks = 0, nil
			for _, o := range s.signals {
				if o.profile == profile && o.ts > from && o.is(c) {
					g.Count++
					if !slices.Contains(g.Tasks, o.task) {
						g.Tasks = append(g.Tasks, o.task)
					}
				}
			}
			if len(g.Tasks) < minTasks {
				continue
			}
		}
		out = append(out, g)
	}
	return out
}

func (g Signal) Cause() Cause { return Cause{g.Class, g.Reason, g.Tier, g.Hash} }
