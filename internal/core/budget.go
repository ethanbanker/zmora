package core

import (
	"fmt"
	"strings"
)

// Billing kinds, as Plan.Billing records them.
//
// Two kinds of dollar cap, because two measured failures pull opposite ways:
//
//   - A default or split cap (ExplicitCost false): only metered work spends
//     money as it runs, so a free (local) call and a subscription call —
//     already paid for — never budget-block. Measured Dec 29: eight helpers
//     split a $0.50 parent into $0.0625 each and blocked instantly on
//     list-price accounting.
//   - An explicit cap the caller set themselves (max_usd, a brief's
//     max_cost_usd): a promise, and list-price accounting counts against it
//     on subscription routes too. Measured Dec 29: max_usd 0.001 produced
//     six subscription calls escalating worker to deep Opus, $0.0877 at list
//     price (88x the cap), because subscription was exempt and the CLI's
//     own budget stop read as a refused reply. An explicit cap therefore
//     blocks before the call (PreflightBudget), the work falls through to a
//     free/local route where one exists, and it never escalates to a dearer
//     tier because of the cap (escalateTo, CanRaise).
const (
	BillingFree         = "free"
	BillingSubscription = "subscription"
	BillingMetered      = "metered"
)

// MinChildCostUSD is the least dollar budget a delegated helper gets, however
// many siblings share the parent. Below this a single metered call's reserved
// cost exceeds the whole budget and the helper blocks before doing anything.
// An explicitly smaller budget in the brief itself is still respected: the
// floor only lifts what splitting the parent produced. It never lifts a
// child past an explicit parent cap: that cap is the caller's promise for
// the whole tree.
const MinChildCostUSD = 0.25

// MeteredSpent is what this task and its returned children have actually
// spent, in money that left the account. Usage.CostUSD and ChildCost keep the
// list-price totals for reporting.
func (t Task) MeteredSpent() float64 { return t.MeteredUSD + t.ChildMeteredUSD }

// ListSpent is the list-price total of this task and its returned children,
// whatever the billing: metered cost as charged, subscription cost at list
// price, free at nothing.
func (t Task) ListSpent() float64 { return t.Usage.CostUSD + t.ChildCost }

// BudgetSpent is what the task's dollar cap is spent against: list price for
// an explicit cap (see above), metered spend for a default/split one.
func (t Task) BudgetSpent() float64 {
	if t.Spec.Budget.ExplicitCost {
		return max(t.ListSpent(), t.MeteredSpent())
	}
	return t.MeteredSpent()
}

// BudgetLeft is what is left of an explicit cap at list price, or -1 when
// there is no explicit cap to be left of.
func (t Task) BudgetLeft() float64 {
	if !t.Spec.Budget.ExplicitCost {
		return -1
	}
	return t.Spec.Budget.MaxCostUSD - t.BudgetSpent()
}

// ChildCostBudget is the dollar budget one of siblings helpers gets. It is the
// parent's remaining budget shared out, floored at MinChildCostUSD (or at the
// brief's own smaller ask) — except under an explicit parent cap, where the
// floor does not apply and no child is given more than the parent has left:
// a $0.001 parent must not mint $0.25 helpers. Delegation itself never
// refuses on budget: a helper that lands on a free route runs whatever the
// parent has left, and a paid call is stopped by PreflightBudget before it
// is made. The trade-off of the floor is that many metered helpers together
// can outspend a default-capped parent; each one individually stays viable.
func ChildCostBudget(parent Task, requested float64, siblings int) float64 {
	if requested <= 0 {
		requested = DefaultCostUSD
	}
	capUSD := parent.Spec.Budget.MaxCostUSD
	if parent.Spec.Budget.ExplicitCost {
		left := max(0, capUSD-parent.BudgetSpent())
		if siblings > 1 {
			left /= float64(siblings)
		}
		return min(requested, left)
	}
	floor := min(requested, MinChildCostUSD)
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
// Zero means the cost cannot be estimated (no prices), which for a call the
// cap guards is itself a reason not to make it.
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
// cost, so a cap is not discovered overshot afterwards. A free call is never
// cost-blocked. A subscription call is blocked only by an explicit cap, at
// list price; a metered call by either cap. The token budget still stops a
// task whose generated tokens are used up, whatever the billing.
func PreflightBudget(t Task, plan Plan, promptTokens int) string {
	if most := t.Spec.Budget.MaxTokens; most > 0 && t.Usage.TokensOut >= most {
		return fmt.Sprintf("generated %d tokens of %d", t.Usage.TokensOut, most)
	}
	if plan.Billing == BillingFree {
		return ""
	}
	if plan.Billing == BillingSubscription && !t.Spec.Budget.ExplicitCost {
		return ""
	}
	capUSD := t.Spec.Budget.MaxCostUSD
	if capUSD <= 0 {
		if t.Spec.Budget.ExplicitCost {
			return "the task's own budget is used up: nothing is left for a paid call, only a free (local) one can run"
		}
		return ""
	}
	est := EstimateCallUSD(plan, promptTokens)
	if est <= 0 {
		return fmt.Sprintf("the task's own budget of $%.4f: no price is set for this %s call, so its cost cannot be limited before it is made", capUSD, plan.Billing)
	}
	if spent := t.BudgetSpent(); spent+est > capUSD {
		return fmt.Sprintf("the task's own budget of $%.4f: $%.4f is spent and this call could cost $%.4f", capUSD, spent, est)
	}
	return ""
}

// overBudget says why a task that is about to ask a model again has used its
// budget, or "". An explicit cap counts list price, so a task that has used
// it stops instead of asking a dearer tier; a default cap counts metered
// spend only. On the helpers tier the dollar cap does not stop it: that tier
// is the free route a budget block falls through to (BudgetDownTo), and a
// paid step there is still refused before the call by PreflightBudget in
// the router, which knows the billing. The token budget stops every tier.
func overBudget(t Task) string {
	b := t.Spec.Budget
	if b.MaxTokens > 0 && t.Usage.TokensOut >= b.MaxTokens {
		return fmt.Sprintf("generated %d tokens of %d", t.Usage.TokensOut, b.MaxTokens)
	}
	if t.Tier == TierHelpers {
		return ""
	}
	if cost := t.BudgetSpent(); b.MaxCostUSD > 0 && cost >= b.MaxCostUSD {
		if b.ExplicitCost {
			return fmt.Sprintf("spent $%.4f at list price of the $%.4f budget that was set for it", cost, b.MaxCostUSD)
		}
		return fmt.Sprintf("spent $%.4f of $%.4f", cost, b.MaxCostUSD)
	}
	return ""
}

// BudgetDownTo is the tier a budget-blocked task may fall through to by
// itself, or "". Mid-task, a dollar budget block (the task's own cap, or a
// daily cap the router refused) moves the work down to the local free tier
// instead of stopping it, when that tier can actually run free — the daemon
// checks that with the router before recording the move, and the timeline
// carries the reason. Not for a token or wall-clock budget (a cheaper model
// does not give those back), not for work a person moved up or that already
// failed below (that was to have a better model or none), not for jobs or
// role tiers, and never from the helpers tier itself.
func BudgetDownTo(t Task) string {
	if SensitiveKeptLocal(t.Spec) != "" {
		return "" // sensitive work does not fall through to the local tier on a budget block
	}
	if t.Spec.Locked() {
		return "" // a locked chat stops at its budget; it does not fall through
	}
	if t.State != StateBlocked || t.Reason != ReasonBudget {
		return ""
	}
	if strings.HasPrefix(t.Detail, "generated ") || strings.HasPrefix(t.Detail, "ran for more than ") {
		return ""
	}
	if t.Tier == "" || t.Tier == TierHelpers || IsRole(t.Tier) || t.Spec.IsLead() {
		return ""
	}
	if t.Spec.Job != nil || t.Raise != "" || t.Spec.Failed != "" {
		return ""
	}
	return TierHelpers
}
