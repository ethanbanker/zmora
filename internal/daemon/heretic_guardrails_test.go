package daemon

import (
	"slices"
	"testing"

	"zmora/internal/core"
)

// A trusted helper (or small tier) is dispatched asking about made-up
// addresses; the owner's trusted chat is not. And a child's result
// names the provider/model that served it, so the parent sees the
// local model did the work.
func TestTrustedHelperAsksAndChildServing(t *testing.T) {
	e := &Engine{tasks: map[string]core.Task{}}
	helper := core.Task{Tier: core.TierHelpers, Spec: core.Spec{Trusted: true, ParentID: "t_0"}}
	if got := e.asks(helper); !slices.Contains(got, core.AskMadeUp) {
		t.Errorf("trusted helper asks %v, want made-up-address", got)
	}
	small := core.Task{Tier: core.TierSmall, Spec: core.Spec{Trusted: true}}
	if got := e.asks(small); !slices.Contains(got, core.AskMadeUp) {
		t.Errorf("trusted small asks %v, want made-up-address", got)
	}
	chat := core.Task{Tier: core.TierHelpers, Spec: core.Spec{Trusted: true, Chat: true}}
	if got := e.asks(chat); len(got) != 0 {
		t.Errorf("owner chat asks %v, want none", got)
	}
	owner := core.Task{Tier: core.TierOrchestrator, Spec: core.Spec{Trusted: true}}
	if got := e.asks(owner); len(got) != 0 {
		t.Errorf("owner task asks %v, want none", got)
	}

	kid := core.Task{ID: "t_1", State: core.StateDone, Tier: core.TierHelpers,
		Steps: []core.Step{{Provider: "steam-engine",
			Response: &core.ModelResponded{Model: "heretic-30b"}}}}
	e.tasks[kid.ID] = kid
	r := e.results([]core.Child{{ID: kid.ID, Goal: "g"}})
	if len(r) != 1 || r[0].Provider != "steam-engine" || r[0].Model != "heretic-30b" {
		t.Errorf("child result serving fields: %+v", r)
	}
}
