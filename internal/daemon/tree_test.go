package daemon

import (
	"testing"

	"zmora/internal/core"
)

func TestATreeSumsEveryDepth(t *testing.T) {
	mk := func(id, parent, state string, in int) core.Task {
		return core.Task{ID: id, State: state, Spec: core.Spec{ParentID: parent}, Usage: core.Usage{TokensIn: in, TokensOut: 1, CostUSD: 0.25}}
	}
	_, running, _ := rows([]core.Task{
		mk("a", "", core.StateRunning, 100),
		mk("b", "a", core.StateRunning, 10),
		mk("c", "b", core.StateFailed, 10),
		mk("d", "b", core.StateWaiting, 10),
		mk("e", "d", core.StateDone, 10),
	})
	if len(running) != 5 {
		t.Fatalf("got %d rows", len(running))
	}
	if got, want := running[0].Below, (Below{Working: 1, Waiting: 1, Done: 1, Failed: 1}); got != want {
		t.Errorf("top: %+v, want %+v", got, want)
	}
	if got, want := running[1].Below, (Below{Waiting: 1, Done: 1, Failed: 1}); got != want {
		t.Errorf("middle: %+v, want %+v", got, want)
	}
	if running[0].Cost != 1.25 || running[1].Cost != 1 {
		t.Errorf("what helpers cost so far is not in it: %v, %v", running[0].Cost, running[1].Cost)
	}
	if running[0].TokIn != 100 || running[0].TokOut != 1 {
		t.Errorf("tokens: %d %d", running[0].TokIn, running[0].TokOut)
	}
	if got := uiBelow(Below{Working: 1, Failed: 2}, 0.5); got != "1 working, 2 failed, $0.50 list price in all" {
		t.Errorf("line: %q", got)
	}
}
