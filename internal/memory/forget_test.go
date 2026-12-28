package memory

import (
	"errors"
	"testing"

	"zmora/internal/core"
)

func TestForgottenStaysForgotten(t *testing.T) {
	h := newHost(t)
	g := Grant{Profile: "p1", ReadShared: true}
	forget := func(g Grant, id string) error {
		return h.do(func(s *State) (core.Event, error) { return s.Forget(g, id, "kim") })
	}
	one := func(claim, value, from string) Fact {
		return Fact{Claim: claim, Subject: "printer port", Value: value, Source: from, Confidence: 0.9}
	}
	first, second := h.episode("p1", "t_1", "Set up the printer", "port 9100"), h.episode("p1", "t_2", "Check the printer", "port 9200")
	h.learn("p1", one("The printer is on 9100", "9100", first))
	h.learn("p1", one("The printer is on 9200", "9200", second))
	c := h.conflicts(g)
	if len(c) != 1 {
		t.Fatalf("%+v", c)
	}
	if err := h.do(func(s *State) (core.Event, error) { return s.Settle(g, c[0].ID, c[0].B, "kim", "") }); err != nil {
		t.Fatal(err)
	}
	if forget(Grant{Profile: "p2", ReadShared: true}, c[0].B) == nil {
		t.Fatal("somebody else can have it forgotten")
	}
	if err := forget(g, c[0].B); err != nil {
		t.Fatal(err)
	}
	check := func() {
		t.Helper()
		// Nor does what was decided against come back.
		for _, x := range h.recall(g, "printer") {
			if x.Kind == KindFact {
				t.Errorf("still there: %+v", x.Record)
			}
		}
		for _, f := range []Fact{one("The printer is on 9200", "9200", second), one("Port 9200 is what the printer has", "9200", second), one("The printer is on 9100", "9100", first)} {
			if err := h.learn("p1", f); !errors.Is(err, ErrKnown) {
				t.Errorf("%s: learned again from the same task: %v", f.Claim, err)
			}
		}
	}
	check()
	h.ix.Close()
	h.open()
	check()

	// How a task went is looked at again at every start.
	if err := forget(g, first); err != nil {
		t.Fatal(err)
	}
	err := h.do(func(s *State) (core.Event, error) {
		return s.Retain(Grant{Profile: "p1"}, Episode{Task: "t_1", Goal: "Set up the printer", Outcome: "done", Evidence: "task:t_1"})
	})
	if !errors.Is(err, ErrKnown) {
		t.Errorf("the task is remembered again: %v", err)
	}
	// But what a new task shows is news.
	if err := h.learn("p1", one("The printer is on 9200", "9200", h.episode("p1", "t_3", "Look at the printer", ""))); err != nil {
		t.Error(err)
	}
	if n := len(h.recall(g, "9200")); n == 0 {
		t.Error("a new source counts for nothing")
	}
}
