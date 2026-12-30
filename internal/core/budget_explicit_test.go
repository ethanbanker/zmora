package core

import (
	"encoding/json"
	"strings"
	"testing"
)

// Dec 29 live QA: max_usd 0.001 produced six subscription calls escalating
// worker to deep Opus, $0.0877 at list price (88x the cap). An explicit cap
// counts list price on subscription routes, blocks before the call, and
// never escalates because of the cap. A default/split cap keeps the older
// metered-only guard (TestFreeAndSubscriptionNeverBudgetBlock).
func TestExplicitCapCountsListPriceOnSubscription(t *testing.T) {
	task := Task{State: StateRunning, Tier: TierOrchestrator,
		Spec: Spec{Budget: Budget{MaxTokens: 100000, MaxCostUSD: 0.001, ExplicitCost: true}}}
	plan := Plan{Billing: BillingSubscription, PriceIn: 3, PriceOut: 15, MaxTokens: 4096}
	if why := PreflightBudget(task, plan, 8000); why == "" || !strings.Contains(why, "0.001") {
		t.Fatalf("tiny explicit cap, subscription call: pre-flight said %q, want a block naming the cap", why)
	}
	// A free call still runs under the same cap: that is the fallthrough.
	if why := PreflightBudget(task, Plan{Billing: BillingFree}, 8000); why != "" {
		t.Fatalf("free call blocked under explicit cap: %s", why)
	}
	// List-price spend counts: after $0.001 of subscription list price the
	// task is over budget even though no money was metered.
	task.Usage.CostUSD = 0.001
	if over := overBudget(task); !strings.Contains(over, "list price") {
		t.Fatalf("explicit cap spent at list price: overBudget %q", over)
	}
	if why := PreflightBudget(task, Plan{Billing: BillingSubscription, ReservedUSD: 0.0001}, 10); why == "" {
		t.Fatal("subscription call after explicit cap spent was allowed")
	}
	// A generous explicit cap with room left allows the call.
	rich := Task{Spec: Spec{Budget: Budget{MaxTokens: 100000, MaxCostUSD: 2, ExplicitCost: true}},
		Usage: Usage{CostUSD: 0.50}}
	if why := PreflightBudget(rich, Plan{Billing: BillingSubscription, ReservedUSD: 0.10}, 1000); why != "" {
		t.Fatalf("explicit cap with room blocked: %s", why)
	}
	// No price: cannot be held to the cap, so it does not run.
	if why := PreflightBudget(rich, Plan{Billing: BillingSubscription}, 1000); why == "" {
		t.Fatal("unpriced subscription call allowed under explicit cap")
	}
	// Explicit cap with nothing left (a child of a spent parent): paid
	// blocked, free allowed, and Normalize does not refill it.
	spent := Task{Spec: Spec{Budget: Budget{MaxCostUSD: 0, ExplicitCost: true}}}
	if why := PreflightBudget(spent, Plan{Billing: BillingSubscription, ReservedUSD: 0.01}, 10); why == "" {
		t.Fatal("paid call allowed with explicit cap of nothing left")
	}
	if got := Normalize(spent.Spec).Budget.MaxCostUSD; got != 0 {
		t.Fatalf("Normalize refilled explicit zero cap to %v", got)
	}
}

// The floor that keeps split helpers viable must not mint money past an
// explicit parent cap.
func TestExplicitParentCapBoundsChildren(t *testing.T) {
	parent := Task{Spec: Spec{Budget: Budget{MaxCostUSD: 0.001, ExplicitCost: true}}}
	if got := ChildCostBudget(parent, DefaultCostUSD, 8); got > 0.001 {
		t.Fatalf("child of $0.001 explicit parent got $%.4f, want at most the parent cap", got)
	}
	parent.Usage.CostUSD = 0.001 // spent at list price
	if got := ChildCostBudget(parent, DefaultCostUSD, 1); got != 0 {
		t.Fatalf("child of spent explicit parent got $%.4f, want 0 (free only)", got)
	}
	// Default parent: floor still applies.
	def := Task{Spec: Spec{Budget: Budget{MaxCostUSD: 0.50}}}
	if got := ChildCostBudget(def, DefaultCostUSD, 8); got != MinChildCostUSD {
		t.Fatalf("default parent child $%.4f, want floor", got)
	}
}

// Escalation policy: a tiny or spent explicit cap bars escalation to a
// dearer tier whatever the failure; a generous one with room does not.
func TestBudgetBarsEscalation(t *testing.T) {
	for _, reason := range []string{ReasonRefusals, ReasonFailures, ReasonWorker, ReasonOutgrown} {
		tiny := Task{State: StateBlocked, Tier: TierOrchestrator, Reason: reason,
			Spec: Spec{Budget: Budget{MaxCostUSD: 0.001, ExplicitCost: true}}}
		if to := escalateTo(tiny); to != "" {
			t.Errorf("tiny explicit cap, %s: escalates to %s", reason, to)
		}
		if CanRaise(tiny) {
			t.Errorf("tiny explicit cap, %s: CanRaise", reason)
		}
		spent := Task{State: StateBlocked, Tier: TierOrchestrator, Reason: reason,
			Spec: Spec{Budget: Budget{MaxCostUSD: 2, ExplicitCost: true}}, Usage: Usage{CostUSD: 2}}
		if to := escalateTo(spent); to != "" {
			t.Errorf("spent explicit cap, %s: escalates to %s", reason, to)
		}
	}
	rich := Task{State: StateBlocked, Tier: TierOrchestrator, Reason: ReasonFailures,
		Spec: Spec{Budget: Budget{MaxCostUSD: 2, ExplicitCost: true}}, Usage: Usage{CostUSD: 0.10}}
	if to := escalateTo(rich); to != TierDeep {
		t.Errorf("generous explicit cap with room: escalates to %q, want deep", to)
	}
	def := Task{State: StateBlocked, Tier: TierOrchestrator, Reason: ReasonFailures,
		Spec: Spec{Budget: Budget{MaxCostUSD: 0.001}}}
	if to := escalateTo(def); to != TierDeep {
		t.Errorf("default cap: escalates to %q, want deep (unchanged)", to)
	}
}

// A CLI budget stop is a budget block, not a refused reply counting toward
// refusal_limit and escalation.
func TestBudgetActionBlocksWithoutEscalating(t *testing.T) {
	task := started(t)
	task.Spec.Budget = Budget{MaxTokens: 100000, MaxCostUSD: 0.001, ExplicitCost: true}
	task.Tier = TierOrchestrator
	req := Next(task).(CallModel).Request
	task = must(t, task, ev(EvModelRequested, req),
		ev(EvModelResponded, ModelResponded{Step: req.Step, Attempt: req.Attempt,
			Action: Action{Kind: ActBudget, Reason: "stopped at the cost budget"},
			Usage:  Usage{TokensIn: 100, CostUSD: 0.001}}))
	if task.Refusals != 0 {
		t.Fatalf("budget stop counted as refusal: %d", task.Refusals)
	}
	next := Next(task)
	emit, ok := next.(Emit)
	if !ok || emit.Type != EvBudgetExceeded {
		t.Fatalf("next after budget stop = %#v, want budget exceeded", next)
	}
}

// A brief's own max_cost_usd is explicit; a filled-in default is not.
func TestParseBriefMarksExplicitCap(t *testing.T) {
	sp, bad := ParseBrief(json.RawMessage(`{"goal":"g","brief":"b","budget":{"max_cost_usd":0.001}}`))
	if len(bad) != 0 || !sp.Budget.ExplicitCost || sp.Budget.MaxCostUSD != 0.001 {
		t.Fatalf("explicit brief cap: %+v %v", sp.Budget, bad)
	}
	sp, _ = ParseBrief(json.RawMessage(`{"goal":"g","brief":"b"}`))
	if sp.Budget.ExplicitCost {
		t.Fatal("no budget in brief marked explicit")
	}
}

// Inherited send capability (full seat / owner chat) does not force worker
// routing; needing to send does.
func TestInheritedSendDoesNotForceWorker(t *testing.T) {
	base := Spec{Goal: "count the lines", Brief: "count", Scope: []string{"."},
		Output: ReadOnly, Verification: "$ wc -l a.txt",
		Capabilities: []string{"read", "work", ClassExternalWrite}}
	if tier, _ := Route(base); tier != TierOrchestrator {
		t.Fatalf("explicit send capability: %s, want worker", tier)
	}
	inherited := base
	inherited.CapsInherited = true
	if tier, why := Route(inherited); tier != TierHelpers {
		t.Fatalf("inherited send capability: %s (%s), want local", tier, why)
	}
	needs := inherited
	needs.NeedsSend = true
	if tier, _ := Route(needs); tier != TierOrchestrator {
		t.Fatalf("needs send: %s, want worker", tier)
	}
}
