package memory

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"zmora/internal/core"
)

// EvForgotten takes a record out of memory because a person, or an agent seat
// its owner gave full access, said so. By says which: a person's name, or
// "agent:..." naming the seat or task, so the log shows who retracted it.
const EvForgotten = "memory.forgotten"

// Forgotten names the record. Its words stay in the event log, with the task they
// came from.
type Forgotten struct {
	ID     string `json:"id"`
	By     string `json:"by"`
	Reason string `json:"reason,omitempty"`
}

// forgot is kept so that a record does not come back from the same tasks: every
// start remembers again what is not known yet.
type forgot struct {
	Tasks []string `json:"tasks"`
}

// said is what a fact claims, whatever its words.
func said(r Record) string {
	if norm(r.Subject) == "" {
		return r.ID
	}
	return id("v_", r.Profile, norm(r.Subject), norm(r.Value))
}

func (s *State) wasForgotten(r Record, from string) bool {
	return slices.Contains(s.forgot[r.ID].Tasks, from) || slices.Contains(s.forgot[said(r)].Tasks, from)
}

func (s *State) forgotten(ev core.Event) (func() changes, error) {
	p, err := decode[Forgotten](ev)
	if err != nil {
		return nil, err
	}
	r, ok := s.recs[p.ID]
	if !ok || r.Profile != ev.Profile {
		return nil, fmt.Errorf("%s remembers no %q", ev.Profile, p.ID)
	}
	if strings.TrimSpace(p.By) == "" {
		return nil, errors.New("having something forgotten needs a who: a person, or an agent seat with full access")
	}
	if len(p.Reason) > 500 {
		return nil, errors.New("the reason is at most 500 characters")
	}
	return func() changes {
		var ch changes
		s.forget(r, &ch)
		ch.recs = slices.DeleteFunc(ch.recs, func(x string) bool { return slices.Contains(ch.gone, x) })
		return ch
	}, nil
}

func (s *State) forget(r Record, ch *changes) {
	delete(s.recs, r.ID)
	ch.gone = append(ch.gone, r.ID)
	keys := append([]string{r.ID, said(r)}, r.Merged...)
	for _, sub := range r.Also {
		keys = append(keys, said(Record{Profile: r.Profile, Subject: sub, Value: r.Value}))
	}
	for _, x := range keys {
		delete(s.merged, x)
		f := s.forgot[x]
		for _, t := range r.Tasks {
			if !slices.Contains(f.Tasks, t) {
				f.Tasks = append(slices.Clone(f.Tasks), t)
			}
		}
		s.forgot[x] = f
		ch.forgot = append(ch.forgot, x)
	}
	var about []Conflict
	for _, c := range s.conflicts {
		if c.A == r.ID || c.B == r.ID {
			about = append(about, c)
		}
	}
	slices.SortFunc(about, func(a, b Conflict) int { return strings.Compare(a.ID, b.ID) })
	for _, c := range about {
		delete(s.conflicts, c.ID)
		ch.settled = append(ch.settled, c.ID)
	}
	for _, c := range about {
		// What a person decided against must not come back because the better one went.
		if o, ok := s.recs[c.loser()]; ok && c.Keep == r.ID && o.Profile == c.Profile {
			s.forget(o, ch)
			continue
		}
		ch.recs = append(ch.recs, s.mark(c)...)
	}
}

// Forget records that a person wants a record gone. by comes from the sign-in, never
// from a model.
func (s *State) Forget(g Grant, id, by string) (core.Event, error) {
	return s.Retract(g, id, by, "")
}

// Retract is Forget with a reason in the log. The caller decides who may: a
// person, or an owner's full-access seat or trusted task, named in by as
// "agent:...". A shared record needs a grant that may write shared.
func (s *State) Retract(g Grant, id, by, reason string) (core.Event, error) {
	r, ok := s.Get(g, id)
	if !ok {
		return core.Event{}, errors.New("that is not remembered, or not yours")
	}
	return s.propose(g, r.Profile, EvForgotten, Forgotten{ID: r.ID, By: by, Reason: strings.TrimSpace(reason)})
}
