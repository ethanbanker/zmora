package daemon

import (
	"math"
	"testing"

	"zmora/internal/core"
	"zmora/internal/model"
	"zmora/internal/store"
)

func TestSavedCountsOnlyWhatLedToAResult(t *testing.T) {
	task := func(id, parent, tier, state string) core.Task {
		return core.Task{ID: id, Tier: tier, State: state, Spec: core.Spec{ParentID: parent}}
	}
	tasks := []core.Task{task("a", "", core.TierOrchestrator, core.StateDone), task("a1", "a", core.TierHelpers, core.StateDone), task("a2", "a", core.TierHelpers, core.StateFailed),
		task("b", "", core.TierOrchestrator, core.StateFailed), task("c", "", core.TierDeep, core.StateDone)}
	calls := []store.TaskCalls{
		{Task: "a", Tier: core.TierOrchestrator, State: "ok", TokensIn: 100_000, TokensOut: 10_000, CostUSD: 0.12},  // $0.30 on the yardstick
		{Task: "a", Tier: core.TierHelpers, State: "ok", Billing: model.Free, TokensIn: 500_000, TokensOut: 50_000}, // given up: it went to a stronger one
		{Task: "a", Tier: core.TierSmall, State: "ok", TokensIn: 2_000, TokensOut: 100, CostUSD: 0.01},              // on the side
		{Task: "a", Tier: core.TierOrchestrator, State: "failed", TokensIn: 9_000, CostUSD: 0.02},                   // paid for nothing
		{Task: "a1", Tier: core.TierHelpers, State: "ok", Billing: model.Free, TokensIn: 50_000, TokensOut: 5_000},  // $0.15
		{Task: "a2", Tier: core.TierHelpers, State: "ok", Billing: model.Free, TokensIn: 50_000, TokensOut: 5_000},  // did not finish
		{Task: "b", Tier: core.TierOrchestrator, State: "ok", TokensIn: 100_000, TokensOut: 10_000, CostUSD: 0.12},  // did not finish
		{Task: "c", Tier: core.TierDeep, State: "ok", TokensIn: 10_000, TokensOut: 1_000, CostUSD: 0.06},            // $0.03, so it cost more
		{Task: "gone", Tier: core.TierOrchestrator, State: "ok", TokensIn: 1, CostUSD: 1},
	}
	near := func(what string, got, want float64) {
		t.Helper()
		if math.Abs(got-want) > 1e-9 {
			t.Errorf("%s: %v, want %v", what, got, want)
		}
	}
	one := func(id string) Saved { return savedBy(calls, tasks, func(x core.Task) bool { return x.ID == id }) }
	a := one("a")
	near("a would cost", a.Yard, 0.45)
	near("a cost", a.Cost, 0.15)
	near("a saved", a.USD, 0.30)
	near("of it at home", a.Local, 0.15)
	if a.Tasks != 1 || a.In != 150_000 || a.Out != 15_000 || one("b").Tasks != 0 || one("a1").Tasks != 0 {
		t.Errorf("%+v, %+v, %+v", a, one("b"), one("a1"))
	}
	if c := one("c"); c.Said() != "$0.03 more" {
		t.Errorf("a dearer model has to be said: %q", c.Said())
	}
	near("all", savedBy(calls, tasks, func(core.Task) bool { return true }).USD, 0.27)
}
