package core

import "testing"

// Locked work does not escalate, cannot be raised to another tier, and does
// not fall through at its budget: it stops where its person locked it.
func TestLockedTaskDoesNotEscalateOrFallThrough(t *testing.T) {
	locked := Task{Tier: TierOrchestrator, State: StateBlocked, Reason: ReasonFailures,
		Spec: Spec{LockedProvider: "box", LockedModel: "m"}}
	if got := escalateTo(locked); got != "" {
		t.Errorf("locked task escalates to %q", got)
	}
	if CanRaise(locked) {
		t.Error("locked task can be raised")
	}
	locked.Reason = ReasonBudget
	if got := BudgetDownTo(locked); got != "" {
		t.Errorf("locked task falls through to %q at its budget", got)
	}
	// A brief cannot set the lock: the fields are not brief fields.
	_, bad := ParseBrief([]byte(`{"goal":"g","brief":"b","locked_provider":"box","locked_model":"m","local_only":true}`))
	if len(bad) != 3 {
		t.Errorf("brief with lock fields: bad = %v, want three unknown fields", bad)
	}
}
