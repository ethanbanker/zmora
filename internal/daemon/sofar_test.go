package daemon

import (
	"testing"

	"zmora/internal/core"
)

func TestSoFarHasWhatHelpersCost(t *testing.T) {
	task := func(id string, usd, below float64, steps ...core.Step) core.Task {
		return core.Task{ID: id, State: core.StateRunning, Usage: core.Usage{CostUSD: usd}, ChildCost: below, Steps: steps}
	}
	asked := func(ids ...string) (s core.Step) {
		for _, id := range ids {
			s.Children = append(s.Children, core.Child{ID: id, Board: id == "board"})
		}
		return s
	}
	back := asked("old")
	back.Returned = []core.ChildResult{{ID: "old", CostUSD: 1}}
	e := &Engine{tasks: map[string]core.Task{"old": task("old", 1, 0), "a": task("a", 2, 0, asked("aa")), "aa": task("aa", 4, 0), "board": task("board", 100, 0)}}
	if x := e.soFar(task("top", 0.5, 1, back, asked("a", "board"))); x.ChildCost != 7 {
		t.Errorf("helpers: %v, want 1 from before and 6 now", x.ChildCost)
	}
	if x := e.soFar(task("top", 0.5, 1, back)); x.ChildCost != 1 {
		t.Errorf("counted twice: %v", x.ChildCost)
	}
}
