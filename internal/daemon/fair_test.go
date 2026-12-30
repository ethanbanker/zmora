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
	slots := func(p, _ string) (int, int) { return map[string]int{"box": 1, "cloud": 2}[p], 0 }
	s := newShare()
	var order []string
	for range 12 { // one slot: strictly in turns, however long either pile is
		x, ok := s.next(&could, slots)
		for ok && x.provider == "cloud" {
			s.take(seat{x.provider, x.model, x.t.Profile}) // never given back: must not matter on the box
			x, ok = s.next(&could, slots)
		}
		if !ok {
			t.Fatal("nobody gets a free slot")
		}
		order = append(order, x.t.Profile)
		at := seat{x.provider, x.model, x.t.Profile}
		s.take(at)
		if y, again := s.next(&could, slots); again && y.provider == "box" {
			t.Fatal("more tasks than slots")
		} else if again {
			s.take(seat{y.provider, y.model, y.t.Profile})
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

// The swarm wave behind gap 3: one provider holding a big model and a
// small one, each capped at 8, provider total 16. Twelve helpers whose
// chain starts on the big model: eight take it, four spill to the
// small one, none queue. Before per-model caps the provider admitted
// 8 total and four queued beside the idle small model. The provider
// total still binds: a seventeenth task queues however the models sit.
func TestPerModelSlotsSwarmWave(t *testing.T) {
	caps := func(provider, model string) (int, int) {
		return 16, map[string]int{"caldera": 8, "nine": 8}[model]
	}
	s := newShare()
	admit := func() (string, bool) {
		model := "caldera"
		if s.full("box", model, caps) {
			model = "nine" // ChooseSpill's half; tested in model
		}
		var could []candidate
		could = append(could, candidate{t: core.Task{Profile: "ada"}, provider: "box", model: model})
		x, ok := s.next(&could, caps)
		if ok {
			s.take(seat{x.provider, x.model, x.t.Profile})
		}
		return model, ok
	}
	split := map[string]int{}
	for range 12 {
		model, ok := admit()
		if !ok {
			t.Fatal("a helper queued while a model had room")
		}
		split[model]++
	}
	if split["caldera"] != 8 || split["nine"] != 4 {
		t.Fatalf("12 helpers split %v, want caldera 8 / nine 4", split)
	}
	for range 4 {
		if _, ok := admit(); !ok {
			t.Fatal("a helper queued before both models were full")
		}
	}
	if _, ok := admit(); ok {
		t.Fatal("seventeenth task admitted past the provider total of 16")
	}
	if s.used["box"] != 16 || s.usedM[modelKey("box", "caldera")] != 8 || s.usedM[modelKey("box", "nine")] != 8 {
		t.Fatalf("used = %v / %v", s.used, s.usedM)
	}
}
