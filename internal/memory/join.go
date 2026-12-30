package memory

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"zmora/internal/core"
)

// EvJoined makes facts that say the same into one.
const EvJoined = "memory.joined"

// Joined names the fact that stays and those it takes over. The words that go stay in
// the event log, and their subjects stay on the record: a new value for any of them
// is still seen as a contradiction.
type Joined struct {
	Keep string   `json:"keep"`
	Gone []string `json:"gone"`
	By   string   `json:"by"` // the task that found it
}

// argued: there is a conflict about it, open or settled. It names the fact by its id,
// and a person can take it up again.
func (s *State) argued(id string) bool {
	for _, c := range s.conflicts {
		if c.A == id || c.B == id {
			return true
		}
	}
	return false
}

// joinable are the facts that could be the same, or why one is not. A model says which
// facts mean the same; that they give the same value is checked here, so the worst it
// can do is to mix up two things that happen to have equal values.
func (s *State) joinable(profile string, ids []string) (rs []Record, err error) {
	for i, x := range ids {
		r, ok := s.recs[x]
		switch {
		case !ok || r.Kind != KindFact || r.Profile != profile || r.Suppressed() || slices.Contains(ids[:i], x):
			return nil, fmt.Errorf("fact %q cannot be joined here", x)
		case r.Superseded != "" || s.argued(x):
			return nil, fmt.Errorf("%s is disputed; a person decides about it", x)
		case norm(r.Value) == "" || norm(r.Value) != norm(s.recs[ids[0]].Value):
			return nil, fmt.Errorf("%s and %s do not have the same value", ids[0], x)
		}
		rs = append(rs, r)
	}
	if len(rs) < 2 {
		return nil, errors.New("it takes two facts to join")
	}
	return rs, nil
}

func (s *State) joined(ev core.Event) (func() changes, error) {
	p, err := decode[Joined](ev)
	if err != nil {
		return nil, err
	}
	rs, err := s.joinable(ev.Profile, append([]string{p.Keep}, p.Gone...))
	if err != nil {
		return nil, err
	}
	out := rs[0]
	out.Tasks, out.Merged, out.Also = slices.Clone(out.Tasks), slices.Clone(out.Merged), slices.Clone(out.Also)
	for _, r := range rs[1:] {
		for _, x := range r.Tasks {
			if !slices.Contains(out.Tasks, x) {
				out.Tasks = append(out.Tasks, x)
			}
		}
		for _, x := range append([]string{r.Subject}, r.Also...) {
			if norm(x) != norm(out.Subject) && !slices.ContainsFunc(out.Also, func(y string) bool { return norm(x) == norm(y) }) {
				out.Also = append(out.Also, x)
			}
		}
		out.Merged = append(append(out.Merged, r.ID), r.Merged...)
		out.Confidence = max(out.Confidence, r.Confidence)
		if when(r.TS).Before(when(out.TS)) {
			out.TS = r.TS
		}
		if when(r.Reinforced).After(when(out.Reinforced)) {
			out.Reinforced, out.Task, out.Source = r.Reinforced, r.Task, r.Source
		}
	}
	out.Count = len(out.Tasks)
	return func() changes {
		for _, x := range out.Merged {
			s.merged[x] = out.ID
			delete(s.recs, x)
		}
		s.recs[out.ID] = out
		return changes{recs: []string{out.ID}, gone: p.Gone}
	}, nil
}

// Join makes the event that makes several facts one. The one best supported stays.
func (s *State) Join(g Grant, ids []string, by string) (core.Event, error) {
	rs, err := s.joinable(g.Profile, ids)
	if err != nil {
		return core.Event{}, err
	}
	slices.SortStableFunc(rs, func(a, b Record) int {
		if a.Count != b.Count {
			return b.Count - a.Count
		}
		if c := len(b.Text) - len(a.Text); c != 0 { // the fuller sentence
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	p := Joined{Keep: rs[0].ID, By: by}
	for _, r := range rs[1:] {
		p.Gone = append(p.Gone, r.ID)
	}
	return s.propose(g, g.Profile, EvJoined, p)
}

// Alike are the facts worth asking about: the same value, under different subjects.
func (s *State) Alike(g Grant, most int) (out []Record) {
	by := map[string][]Record{}
	var keys []string
	for _, r := range s.visible(g) {
		v := norm(r.Value)
		if r.Kind != KindFact || r.Profile != g.Profile || v == "" || r.Superseded != "" || s.argued(r.ID) {
			continue
		}
		if by[v] == nil {
			keys = append(keys, v)
		}
		by[v] = append(by[v], r)
	}
	slices.Sort(keys)
	for _, k := range keys {
		if rs := by[k]; len(rs) > 1 && len(out)+len(rs) <= most {
			out = append(out, rs...)
		}
	}
	return out
}
