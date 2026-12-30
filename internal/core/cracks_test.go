package core

import "testing"

// A helper explicitly briefed local never escalates to a paid tier by
// itself; it stays blocked for its parent or a person to decide.
// Auto-routed local work still escalates: nobody pinned it.
func TestExplicitLocalNeverEscalatesByItself(t *testing.T) {
	for _, reason := range []string{ReasonWorker, ReasonOutgrown, ReasonFailures, ReasonRefusals} {
		pinned := Task{State: StateBlocked, Tier: TierHelpers, Reason: reason,
			Spec: Spec{Tier: TierHelpers, ParentID: "p"}}
		if to := escalateTo(pinned); to != "" {
			t.Errorf("explicit local, %s: escalates to %s", reason, to)
		}
		if !Settled(pinned) {
			t.Errorf("explicit local, %s: not settled, parent would wait for ever", reason)
		}
		if _, ok := Next(pinned).(Wait); !ok {
			t.Errorf("explicit local, %s: Next is %T, want Wait", reason, Next(pinned))
		}
		auto := pinned
		auto.Spec.Tier = TierAuto
		if to := escalateTo(auto); to != TierOrchestrator {
			t.Errorf("auto local, %s: escalates to %q, want worker", reason, to)
		}
	}
	// A person may still raise it openly.
	pinned := Task{State: StateBlocked, Tier: TierHelpers, Reason: ReasonWorker,
		Spec: Spec{Tier: TierHelpers, ParentID: "p"}}
	if !CanRaise(pinned) {
		t.Error("explicit local cannot be raised by a person")
	}
}

// Estimated usage stays estimated in the aggregate: a task whose one
// failed call was estimated and whose next call was measured does not
// present its totals as exact.
func TestEstimatedUsageSurvivesAggregation(t *testing.T) {
	task := batchTask(t)
	req := Next(task).(CallModel).Request
	task = must(t, task, ev(EvModelRequested, req),
		ev(EvModelFailed, ModelFailed{Step: req.Step, Attempt: req.Attempt, Error: "provider died",
			Usage: Usage{TokensIn: 4200, CostUSD: 0.01, Estimated: true}}))
	if !task.Usage.Estimated || task.Usage.TokensIn != 4200 {
		t.Fatalf("after estimated failure: %+v", task.Usage)
	}
	req = Next(task).(CallModel).Request
	task = must(t, task, ev(EvModelRequested, req),
		ev(EvModelResponded, ModelResponded{Step: req.Step, Attempt: req.Attempt,
			Action: Action{Kind: ActBlocked, Reason: "done testing"},
			Usage:  Usage{TokensIn: 100, TokensOut: 10}}))
	if !task.Usage.Estimated {
		t.Fatalf("measured call washed the estimate out: %+v", task.Usage)
	}
}
