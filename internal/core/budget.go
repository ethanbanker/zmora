package core

import "fmt"

// Billing kinds, as Plan.Billing records them. Only metered work spends money
// as it runs: a free (local) call costs nothing and a subscription is already
// paid for, so neither may budget-block a task. Their list-price cost is still
// recorded in Usage for the timeline; it just is not what the dollar budget
// is spent against. Measured Dec 29: eight helpers split a $0.50 parent into
// $0.0625 each and blocked instantly on list-price accounting.
const (
	BillingFree         = "free"
	BillingSubscription = "subscription"
	BillingMetered      = "metered"
)

// MinChildCostUSD is the least dollar budget a delegated helper gets, however
// many siblings share the parent. Below this a single metered call's reserved
// cost exceeds the whole budget and the helper blocks before doing anything.
// An explicitly smaller budget in the brief itself is still respected: the
// floor only lifts what splitting the parent produced.
const MinChildCostUSD = 0.25

// MeteredSpent is what this task and its returned children have actually
// spent, in money that left the account. Usage.CostUSD and ChildCost keep the
// list-price totals for reporting.
func (t Task) MeteredSpent() float64 { return t.MeteredUSD + t.ChildMeteredUSD }

// ChildCostBudget is the dollar budget one of siblings helpers gets. It is the
// parent's remaining metered budget shared out, floored at MinChildCostUSD
// (or at the brief's own smaller ask). Delegation itself never refuses on
// budget: a helper that lands on a free or subscription route runs whatever
// the parent has left, and a metered call is stopped by PreflightBudget
// before it is made. The trade-off of the floor is that many metered helpers
// together can outspend the parent; each one individually stays viable.
func ChildCostBudget(parent Task, requested float64, siblings int) float64 {
	if requested <= 0 {
		requested = DefaultCostUSD
	}
	floor := min(requested, MinChildCostUSD)
	capUSD := parent.Spec.Budget.MaxCostUSD
	if capUSD <= 0 || siblings <= 1 {
		return max(requested, floor)
	}
	share := (capUSD - parent.MeteredSpent()) / float64(siblings)
	// The floor lifts a split, never the brief's own ask: a child is not
	// given more than it asked for, nor less than the floor unless it asked
	// for less.
	return min(requested, max(share, floor))
}

// EstimateCallUSD is the most one call can cost, from the plan's reservation
// or, failing that, its prices: promptTokens in, the plan's token cap out.
// Zero means the cost cannot be estimated (no prices), which for a metered
// call is itself a reason not to make it.
func EstimateCallUSD(plan Plan, promptTokens int) float64 {
	if plan.ReservedUSD > 0 {
		return plan.ReservedUSD
	}
	if plan.PriceIn <= 0 && plan.PriceOut <= 0 {
		return 0
	}
	return (float64(max(0, promptTokens))*plan.PriceIn + float64(max(0, plan.MaxTokens))*plan.PriceOut) / 1e6
}

// PreflightBudget says why the next model call must not be made, or "" to go
// ahead. It is checked before the call, against the call's estimated worst
// cost, so a cap is not discovered overshot afterwards (measured Dec 29: a
// $0.001 cap stopped at $0.0081, post-hoc). Free and subscription calls are
// never cost-blocked; the token budget still stops a task whose generated
// tokens are used up, whatever the billing.
func PreflightBudget(t Task, plan Plan, promptTokens int) string {
	if most := t.Spec.Budget.MaxTokens; most > 0 && t.Usage.TokensOut >= most {
		return fmt.Sprintf("generated %d tokens of %d", t.Usage.TokensOut, most)
	}
	if plan.Billing != BillingMetered {
		return ""
	}
	capUSD := t.Spec.Budget.MaxCostUSD
	if capUSD <= 0 {
		return ""
	}
	est := EstimateCallUSD(plan, promptTokens)
	if est <= 0 {
		return "no price is set for this metered call, so its cost cannot be limited before it is made"
	}
	if spent := t.MeteredSpent(); spent+est > capUSD {
		return fmt.Sprintf("the task's own budget of $%.4f: $%.4f is spent and this call could cost $%.4f", capUSD, spent, est)
	}
	return ""
}

// overBudget says why a task that is about to ask a model again has used its
// budget, or "". Dollars count metered spend only (see BillingFree).
func overBudget(t Task) string {
	b := t.Spec.Budget
	if b.MaxTokens > 0 && t.Usage.TokensOut >= b.MaxTokens {
		return fmt.Sprintf("generated %d tokens of %d", t.Usage.TokensOut, b.MaxTokens)
	}
	if cost := t.MeteredSpent(); b.MaxCostUSD > 0 && cost >= b.MaxCostUSD {
		return fmt.Sprintf("spent $%.4f of $%.4f", cost, b.MaxCostUSD)
	}
	return ""
}
