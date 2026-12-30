package core

import (
	"strings"
	"testing"
)

// Mid-task downward fallthrough: a dollar budget block on a paid tier may
// move to local, keeping the attempt; token/wall budgets, moved-up work,
// work that failed below, jobs and role tiers may not. On local the dollar
// cap no longer stops the task (the router still refuses a paid step
// there), but the token cap does.
func TestBudgetDownFallthrough(t *testing.T) {
	mk := func(mut func(*Task)) Task {
		task := Task{State: StateBlocked, Tier: TierOrchestrator, Reason: ReasonBudget,
			Detail: "spent $0.5000 of $0.5000",
			Spec:   Spec{Goal: "g", Brief: "b", Budget: Budget{MaxTokens: 1000, MaxCostUSD: 0.5}}}
		if mut != nil {
			mut(&task)
		}
		return task
	}
	if got := BudgetDownTo(mk(nil)); got != TierHelpers {
		t.Fatalf("budget-blocked worker: down to %q, want local", got)
	}
	for name, mut := range map[string]func(*Task){
		"token budget":  func(t *Task) { t.Detail = "generated 1000 tokens of 1000" },
		"wall budget":   func(t *Task) { t.Detail = "ran for more than 1800 s" },
		"already local": func(t *Task) { t.Tier = TierHelpers },
		"moved up":      func(t *Task) { t.Raise = TierDeep },
		"failed below":  func(t *Task) { t.Spec.Failed = "local" },
		"job":           func(t *Task) { t.Spec.Job = &Job{} },
		"not budget":    func(t *Task) { t.Reason = ReasonWorker },
		"not blocked":   func(t *Task) { t.State = StateRunning },
	} {
		if got := BudgetDownTo(mk(mut)); got != "" {
			t.Errorf("%s: down to %q, want no move", name, got)
		}
	}

	// The move itself, through the log: attempt and steps carry over.
	task := must(t, Task{},
		ev(EvTaskCreated, Spec{Goal: "g", Brief: "b", Tier: TierOrchestrator, Capabilities: []string{"work"},
			Budget: Budget{MaxTokens: 100000, MaxCostUSD: 0.5}}),
		ev(EvTaskDispatched, Dispatched{Tier: TierOrchestrator}),
		ev(EvBudgetExceeded, Blocked{Reason: ReasonBudget, Detail: "spent $0.5000 of $0.5000"}))
	down := ev(EvTaskEscalated, Escalated{From: TierOrchestrator, To: TierHelpers,
		Reason: "the budget cannot cover a paid call on the orchestrator tier, so it runs on the helpers tier, on a free model"})
	task = must(t, task, down)
	if task.State != StateRunning || task.Tier != TierHelpers || !strings.Contains(task.TierReason, "helpers tier, on a free model") {
		t.Fatalf("after fallthrough: %+v", task)
	}
	if len(task.Prior) != 1 || !strings.Contains(task.Prior[0], "orchestrator tier stopped") {
		t.Errorf("prior = %v", task.Prior)
	}
	// Replay folds the same event the same way.
	blocked := must(t, Task{},
		ev(EvTaskCreated, Spec{Goal: "g", Brief: "b", Tier: TierOrchestrator, Capabilities: []string{"work"}}),
		ev(EvTaskDispatched, Dispatched{Tier: TierOrchestrator}),
		ev(EvBudgetExceeded, Blocked{Reason: ReasonBudget, Detail: "spent $0.5000 of $0.5000"}))
	back, err := Replay(blocked, down)
	if err != nil || back.Tier != TierHelpers || back.State != StateRunning || back.AttemptStart != task.AttemptStart {
		t.Errorf("replay: %+v %v", back, err)
	}
	// A down move the rules forbid is refused live.
	bad := mk(func(t *Task) { t.Raise = TierDeep })
	bad.ID = "t_bad"
	if _, err := Apply(bad, down); err == nil {
		t.Error("moved-up task fell through live")
	}

	// On local, the spent dollar cap does not stop the next call; the
	// token cap still does.
	local := Task{State: StateRunning, Tier: TierHelpers, MeteredUSD: 5,
		Spec: Spec{Budget: Budget{MaxTokens: 1000, MaxCostUSD: 0.5}}}
	if over := overBudget(local); over != "" {
		t.Errorf("local over dollar budget: %q", over)
	}
	local.Usage.TokensOut = 1000
	if over := overBudget(local); !strings.Contains(over, "tokens") {
		t.Errorf("local over token budget: %q", over)
	}
}
