package daemon

import (
	"slices"
	"strings"
	"testing"

	"zmora/internal/core"
)

func TestSlotsAreSharedFairly(t *testing.T) {
	var could []candidate
	add := func(who, provider string, n int) {
		for range n {
			could = append(could, candidate{t: core.Task{Profile: who}, provider: provider})
		}
	}
	add("ada", "box", 9)
	add("ada", "cloud", 3)
	add("ben", "box", 3)
	slots := func(p string) int { return map[string]int{"box": 1, "cloud": 2}[p] }
	s := newShare()
	var order []string
	for range 12 { // one slot: strictly in turns, however long either pile is
		x, ok := s.next(&could, slots)
		for ok && x.provider == "cloud" {
			s.take(seat{x.provider, x.t.Profile}) // never given back: must not matter on the box
			x, ok = s.next(&could, slots)
		}
		if !ok {
			t.Fatal("nobody gets a free slot")
		}
		order = append(order, x.t.Profile)
		at := seat{x.provider, x.t.Profile}
		s.take(at)
		if y, again := s.next(&could, slots); again && y.provider == "box" {
			t.Fatal("more tasks than slots")
		} else if again {
			s.take(seat{y.provider, y.t.Profile})
		}
		s.leave(at)
	}
	if got := strings.Join(order, " "); got != "ada ben ada ben ada ben ada ada ada ada ada ada" {
		t.Fatal(got)
	}
}

func TestUrgentOnlyCountsAmongOnesOwn(t *testing.T) {
	q := func(id, who string, p int) core.Task {
		return core.Task{ID: id, Profile: who, Priority: p, State: core.StateQueued}
	}
	var ids []string
	for _, x := range byPriority([]core.Task{q("a1", "ada", -1), q("b1", "ben", 0), q("a2", "ada", 1), q("a3", "ada", 0), q("b2", "ben", 1)}) {
		ids = append(ids, x.ID)
	}
	if !slices.Equal(ids, []string{"a2", "b2", "a3", "a1", "b1"}) {
		t.Fatal(ids)
	}
}
