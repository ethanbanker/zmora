package model

import (
	"errors"
	"strings"
	"testing"
	"time"

	"zmora/internal/core"
)

// Dec 29 live QA: max_usd 0.001 on a worker chain of Sonnet (subscription)
// then local must fall through to the free tier before any subscription
// call is made — not escalate to deep Opus at 88x the cap.
func TestTinyExplicitCapFallsThroughToLocal(t *testing.T) {
	c := config()
	c.Chains["ada"][core.TierOrchestrator] = Chain{OnFallback: Tell, Steps: []Step{{Provider: "a1", Model: "sonnet"}}}
	c.Chains["ada"][core.TierDeep] = Chain{OnFallback: Tell, Steps: []Step{{Provider: "a1", Model: "opus"}}}
	r := open(t, c)
	for _, id := range []string{"a1", "box"} {
		r.of(id).checked, r.of(id).signedIn = time.Now(), true
	}
	spent := func(string, string, string) (float64, error) { return 0, nil }
	task := core.Task{Profile: "ada", Tier: core.TierOrchestrator,
		Spec: core.Spec{Goal: "g", Brief: "b", Budget: core.Budget{MaxTokens: 100000, MaxCostUSD: 0.001, ExplicitCost: true}}}

	// The worker tier itself refuses before the call, as the task's budget.
	_, err := r.Choose(task, core.TierOrchestrator, spent)
	var no *Unavailable
	if !errors.As(err, &no) || !no.OverTask || !strings.Contains(no.Why, "0.001") {
		t.Fatalf("tiny cap on sonnet: err %v, want OverTask naming the cap", err)
	}
	// Deep is dearer still: also refused, never the escape hatch.
	if _, err := r.Choose(task, core.TierDeep, spent); !errors.As(err, &no) || !no.OverTask {
		t.Fatalf("tiny cap on opus: err %v, want OverTask", err)
	}
	// Fallthrough lands on the local free tier, with the reason in words.
	tier, why := r.BudgetFallthrough(task, core.TierOrchestrator, spent)
	if tier != core.TierHelpers || !strings.Contains(why, "helpers tier, on a free model") || !strings.Contains(why, "instead of escalating") {
		t.Fatalf("fallthrough = %q %q, want local with reason", tier, why)
	}
	ch, err := r.Choose(task, core.TierHelpers, spent)
	if err != nil || ch.Plan.Billing != Free {
		t.Fatalf("local choice under tiny cap: %+v %v", ch, err)
	}

	// A generous explicit cap runs on Sonnet, with a list-price reserve.
	task.Spec.Budget.MaxCostUSD = 2
	ch, err = r.Choose(task, core.TierOrchestrator, spent)
	if err != nil || ch.Plan.Billing != Subscription || ch.Plan.ReservedUSD <= 0 || ch.Plan.ReservedUSD > 2 {
		t.Fatalf("generous explicit cap on sonnet: %+v %v", ch, err)
	}
	if tier, _ := r.BudgetFallthrough(task, core.TierOrchestrator, spent); tier != "" {
		t.Fatalf("generous cap fell through to %q", tier)
	}
	// List-price spend near the cap blocks the next subscription call.
	task.Usage.CostUSD = 1.99
	if _, err := r.Choose(task, core.TierOrchestrator, spent); !errors.As(err, &no) || !no.OverTask {
		t.Fatalf("list price near explicit cap: err %v, want OverTask", err)
	}

	// A default cap does not block subscription work at all (split helpers).
	task.Spec.Budget = core.Budget{MaxTokens: 100000, MaxCostUSD: 0.001}
	task.Usage.CostUSD = 5
	if ch, err := r.Choose(task, core.TierOrchestrator, spent); err != nil || ch.Plan.Billing != Subscription {
		t.Fatalf("default cap blocked subscription: %+v %v", ch, err)
	}
}

// A trivial helper's standing prompt is trimmed; a substantial helper's is
// not. Sizes measured Dec 29: worker helper 8151 chars before, ~2898 after.
// Dec 30 tooling audit: trivial helpers keep file_read/list/search (the
// shell-improvisation fix), ceilings raised by that remainder. file_write/
// file_edit join them (helpers are who writes files; sed/echo was the
// improvisation), ceilings raised by that remainder after trimming.
func TestTrivialHelperPromptTrimmed(t *testing.T) {
	trivial := core.Task{ID: "t1", Profile: "ada", Tier: core.TierOrchestrator,
		Spec: core.Spec{ParentID: "p1", Goal: "count", Brief: "count lines", Scope: []string{"."},
			Output: core.ReadOnly, Verification: "$ wc -l a.txt",
			Capabilities: []string{"read", "work"}, Trusted: true}}
	sys := system(trivial, false)
	if len(sys) > 3900 {
		t.Errorf("trivial worker helper prompt %d chars, want under 3900 (was 8151)", len(sys))
	}
	if strings.Contains(sys, "Brief fields:") {
		t.Error("trivial helper still carries the full delegate brief format")
	}
	if !strings.Contains(sys, "Tool delegate:") || !strings.Contains(sys, "platform") {
		t.Error("trivial helper lost delegate or the naming of trimmed tools")
	}
	big := trivial
	big.Spec.Brief = strings.Repeat("context ", 600) // long brief: full prompt
	big.Spec.Output = "out.txt"
	big.Spec.Verification = "reads well"
	if sys := system(big, false); !strings.Contains(sys, "Brief fields:") {
		t.Error("substantial helper lost the full delegate brief format")
	}
	local := trivial
	local.Tier = core.TierHelpers
	if sys := system(local, false); len(sys) > 2950 {
		t.Errorf("local helper prompt %d chars, want under 2950 (was 3208)", len(sys))
	}
}

// Mid-task, the fall-through is not explicit-cap only: a default cap spent
// on metered work, and a daily cap used up, both move down to free instead
// of stopping. A token budget does not: local cannot give tokens back.
func TestDefaultAndDailyBudgetFallThrough(t *testing.T) {
	c := config()
	c.Chains["ada"][core.TierOrchestrator] = Chain{OnFallback: Tell, Steps: []Step{
		{Provider: "api", Model: "big", PriceIn: f(1), PriceOut: f(10)}}}
	r := open(t, c)
	for _, id := range []string{"api", "box"} {
		r.of(id).checked, r.of(id).signedIn = time.Now(), true
	}
	none := func(string, string, string) (float64, error) { return 0, nil }
	// Default cap, metered spend already at it.
	task := core.Task{Profile: "ada", Tier: core.TierOrchestrator, MeteredUSD: 0.5,
		Spec: core.Spec{Goal: "g", Brief: "b", Budget: core.Budget{MaxTokens: 100000, MaxCostUSD: 0.5}}}
	if tier, why := r.BudgetFallthrough(task, core.TierOrchestrator, none); tier != core.TierHelpers ||
		!strings.Contains(why, "instead of escalating or stopping") {
		t.Errorf("default cap fallthrough = %q %q", tier, why)
	}
	// Daily cap used up, task budget untouched.
	c.DailyUSD = map[string]float64{"ada": 1}
	r = open(t, c)
	for _, id := range []string{"api", "box"} {
		r.of(id).checked, r.of(id).signedIn = time.Now(), true
	}
	task.MeteredUSD = 0
	used := func(string, string, string) (float64, error) { return 1, nil }
	if tier, _ := r.BudgetFallthrough(task, core.TierOrchestrator, used); tier != core.TierHelpers {
		t.Errorf("daily cap fallthrough = %q, want local", tier)
	}
	// Token budget: no move.
	task.Usage.TokensOut = 100000
	if tier, _ := r.BudgetFallthrough(task, core.TierOrchestrator, none); tier != "" {
		t.Errorf("token budget fell through to %q", tier)
	}
}
