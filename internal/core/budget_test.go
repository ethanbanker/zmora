package core

import (
	"strings"
	"testing"
)

// Fix 3, measured Dec 29: 8 helpers from a $0.50 parent got $0.0625 each and
// budget-blocked instantly. The split is floored, and free/subscription work
// never budget-blocks at all.
func TestChildBudgetFloor(t *testing.T) {
	parent := Task{Spec: Spec{Budget: Budget{MaxCostUSD: 0.50}}}
	if got := ChildCostBudget(parent, DefaultCostUSD, 8); got != MinChildCostUSD {
		t.Fatalf("8 helpers from $0.50: child budget $%.4f, want floored $%.2f (was $0.0625)", got, MinChildCostUSD)
	}
	if got := ChildCostBudget(parent, DefaultCostUSD, 1); got != DefaultCostUSD {
		t.Fatalf("one helper: $%.4f, want its full ask", got)
	}
	rich := Task{Spec: Spec{Budget: Budget{MaxCostUSD: 8}}}
	if got := ChildCostBudget(rich, 2, 8); got != 1 {
		t.Fatalf("share above the floor stands: $%.4f, want $1", got)
	}
	if got := ChildCostBudget(rich, DefaultCostUSD, 8); got != DefaultCostUSD {
		t.Fatalf("child given more than it asked: $%.4f", got)
	}
	// An explicitly tiny ask in the brief is the author's choice, not a split.
	if got := ChildCostBudget(parent, 0.01, 8); got != 0.01 {
		t.Fatalf("explicit $0.01 ask lifted to $%.4f", got)
	}
	// Parent metered budget spent: delegation still admits (free helpers
	// run; metered calls pre-flight), at the floor.
	spent := Task{Spec: Spec{Budget: Budget{MaxCostUSD: 0.50}}, MeteredUSD: 0.50}
	if got := ChildCostBudget(spent, DefaultCostUSD, 8); got != MinChildCostUSD {
		t.Fatalf("spent parent: child budget $%.4f, want floor", got)
	}
}

// Free and subscription calls are never cost-blocked, however large the
// list-price total grows past the dollar budget; metered spend is.
func TestFreeAndSubscriptionNeverBudgetBlock(t *testing.T) {
	for _, billing := range []string{BillingFree, BillingSubscription} {
		task := Task{State: StateRunning, Tier: TierHelpers,
			Spec:  Spec{Budget: Budget{MaxTokens: 100000, MaxCostUSD: 0.0625}},
			Usage: Usage{TokensOut: 10, CostUSD: 5}} // list price far past the cap
		if over := overBudget(task); over != "" {
			t.Errorf("%s: budget-blocked on list price: %s", billing, over)
		}
		if why := PreflightBudget(task, Plan{Billing: billing, ReservedUSD: 5}, 1000); why != "" {
			t.Errorf("%s: pre-flight blocked: %s", billing, why)
		}
	}
	metered := Task{Spec: Spec{Budget: Budget{MaxCostUSD: 0.50}}, MeteredUSD: 0.50}
	if overBudget(metered) == "" {
		t.Fatal("metered spend at the cap did not block")
	}
	// Children's metered spend counts toward the parent; their list price
	// does not.
	parent := Task{Spec: Spec{Budget: Budget{MaxCostUSD: 0.50}}, ChildCost: 9, ChildMeteredUSD: 0.10}
	if overBudget(parent) != "" {
		t.Fatal("children's list price blocked the parent")
	}
	parent.ChildMeteredUSD = 0.50
	if overBudget(parent) == "" {
		t.Fatal("children's metered spend did not block the parent")
	}
}

// Metered spend is folded from the request's billing, and token counts
// (cache included) are recorded on the task for the timeline.
func TestMeteredSpendAndTokensFolded(t *testing.T) {
	task := started(t)
	task.Spec.Budget = Budget{MaxTokens: 100000, MaxCostUSD: 0.50}
	req := Next(task).(CallModel).Request
	req.Billing = BillingMetered
	task = must(t, task, ev(EvModelRequested, req),
		ev(EvModelResponded, ModelResponded{Step: req.Step, Attempt: req.Attempt,
			Action: Action{Kind: ActBlocked, Reason: "x"},
			Usage:  Usage{TokensIn: 1000, TokensOut: 200, CostUSD: 0.30, CacheRead: 800, CacheWrite: 50}}))
	if task.MeteredUSD != 0.30 || task.Usage.TokensIn != 1000 || task.Usage.TokensOut != 200 ||
		task.Usage.CacheRead != 800 || task.Usage.CacheWrite != 50 {
		t.Fatalf("folded usage/metered wrong: %+v metered $%.2f", task.Usage, task.MeteredUSD)
	}
}

// Fix 8, measured Dec 29: a $0.001 cap stopped at $0.0081, post-hoc. The
// pre-flight check blocks that call before it is made, and allows one that
// fits.
func TestBudgetPreflight(t *testing.T) {
	task := Task{Spec: Spec{Budget: Budget{MaxTokens: 100000, MaxCostUSD: 0.001}}}
	plan := Plan{Billing: BillingMetered, ReservedUSD: 0.0081, MaxTokens: 4096}
	if why := PreflightBudget(task, plan, 2000); why == "" || !strings.Contains(why, "0.001") {
		t.Fatalf("$0.001 cap, $0.0081 call: pre-flight said %q, want a block naming the cap", why)
	}
	plan.ReservedUSD = 0.0009
	if why := PreflightBudget(task, plan, 2000); why != "" {
		t.Fatalf("call that fits blocked: %s", why)
	}
	// Estimated from prices when there is no reservation.
	plan = Plan{Billing: BillingMetered, PriceIn: 3, PriceOut: 15, MaxTokens: 1000}
	if est := EstimateCallUSD(plan, 1000); est != 0.018 {
		t.Fatalf("estimate $%.4f, want $0.018", est)
	}
	if why := PreflightBudget(task, plan, 1000); why == "" {
		t.Fatal("priced estimate over the cap was allowed")
	}
	// Metered with no price at all cannot be limited, so it does not run.
	if why := PreflightBudget(task, Plan{Billing: BillingMetered}, 1000); why == "" {
		t.Fatal("unpriced metered call was allowed under a cap")
	}
	// Spent already: even a cheap call is blocked before, not after.
	task.MeteredUSD = 0.001
	if why := PreflightBudget(task, Plan{Billing: BillingMetered, ReservedUSD: 0.0001}, 10); why == "" {
		t.Fatal("call after the cap was spent was allowed")
	}
	// Token budget exhausted blocks every billing before the call.
	task = Task{Spec: Spec{Budget: Budget{MaxTokens: 100}}, Usage: Usage{TokensOut: 100}}
	if why := PreflightBudget(task, Plan{Billing: BillingFree}, 10); why == "" {
		t.Fatal("token-exhausted task was allowed another call")
	}
	// No cap set: metered runs.
	task = Task{Spec: Spec{Budget: Budget{MaxTokens: 100000}}}
	if why := PreflightBudget(task, Plan{Billing: BillingMetered, ReservedUSD: 99}, 10); why != "" {
		t.Fatalf("uncapped task blocked: %s", why)
	}
}
