package core

import "testing"

// A helper explicitly briefed local never escalates to a paid tier by
// itself; it stays blocked for its parent or a person to decide.
// Auto-routed local work still escalates: nobody pinned it.
func TestExplicitLocalNeverEscalatesByItself(t *testing.T) {
	for _, reason := range []string{ReasonWorker, ReasonOutgrown, ReasonFailures, ReasonRefusals} {
		pinned := Task{State: StateBlocked, Tier: TierLocal, Reason: reason,
			Spec: Spec{Tier: TierLocal, ParentID: "p"}}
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
		if to := escalateTo(auto); to != TierWorker {
			t.Errorf("auto local, %s: escalates to %q, want worker", reason, to)
		}
	}
	// A person may still raise it openly.
	pinned := Task{State: StateBlocked, Tier: TierLocal, Reason: ReasonWorker,
		Spec: Spec{Tier: TierLocal, ParentID: "p"}}
	if !CanRaise(pinned) {
		t.Error("explicit local cannot be raised by a person")
	}
}
