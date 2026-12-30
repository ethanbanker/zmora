package model

import (
	"errors"
	"strings"
	"testing"
	"time"

	"zmora/internal/core"
)

// A chat locked with /models runs on that provider and model alone: no
// fall-through to the next chain step, no budget fall-through to free, and a
// refusal names the lock and the way out.
func TestLockedChatNeverFallsThrough(t *testing.T) {
	c := config()
	c.Chains["ada"][core.RoleEmbed] = Chain{OnFallback: Tell, Steps: []Step{{Provider: "box", Model: "embed-1"}}}
	r := open(t, c)
	for _, id := range []string{"a1", "a2", "api", "box"} {
		r.of(id).checked, r.of(id).signedIn = time.Now(), true
	}
	spent := func(string, string, string) (float64, error) { return 0, nil }
	task := core.Task{Profile: "ada", Tier: core.TierOrchestrator,
		Spec: core.Spec{Goal: "g", Brief: "b", Budget: core.Budget{MaxTokens: 100000, MaxCostUSD: 5},
			LockedProvider: "a2", LockedModel: "m"}}

	// The second chain step, because the lock says so — not the first.
	ch, err := r.Choose(task, core.TierOrchestrator, spent)
	if err != nil || ch.Provider != "a2" || ch.Model != "m" {
		t.Fatalf("locked choice = %+v, %v; want a2/m", ch, err)
	}
	// A locked model outside the tier's chain still runs: any available
	// model may be locked, on any tier.
	task.Spec.LockedProvider, task.Spec.LockedModel = "box", "m"
	ch, err = r.Choose(task, core.TierDeep, spent)
	if err != nil || ch.Provider != "box" || ch.Plan.Billing != Free {
		t.Fatalf("locked deep choice = %+v, %v; want box free", ch, err)
	}
	// The embedding role is exempt: it needs an embedding model.
	ch, err = r.Choose(task, core.RoleEmbed, spent)
	if err != nil || ch.Model != "embed-1" {
		t.Fatalf("embed choice under lock = %+v, %v; want embed-1", ch, err)
	}

	// Locked provider resting: blocked plainly, never the sibling.
	task.Spec.LockedProvider, task.Spec.LockedModel = "a2", "m"
	r.Rest("a2", time.Now().Add(10*time.Minute), "rate limited")
	_, err = r.Choose(task, core.TierOrchestrator, spent)
	var no *Unavailable
	if !errors.As(err, &no) || !strings.Contains(no.Why, "locked to a2/m") || !strings.Contains(no.Why, "/model auto") {
		t.Fatalf("resting locked provider: %v, want a plain lock refusal", err)
	}
	if no.Hold {
		t.Fatal("a ten-minute rest under lock should surface, not wait silently")
	}

	// Budget still enforced under lock, and no fall-through to free.
	task.Spec.LockedProvider, task.Spec.LockedModel = "a1", "sonnet"
	task.Spec.Budget = core.Budget{MaxTokens: 100000, MaxCostUSD: 0.001, ExplicitCost: true}
	_, err = r.Choose(task, core.TierOrchestrator, spent)
	if !errors.As(err, &no) || !no.OverTask || !strings.Contains(no.Why, "/model auto") {
		t.Fatalf("tiny cap under lock: %v, want OverTask naming the unlock", err)
	}
	if tier, _ := r.BudgetFallthrough(task, core.TierOrchestrator, spent); tier != "" {
		t.Fatalf("locked task fell through to %q", tier)
	}
}

// /local: only free steps run, whatever the tier; with none, it says so.
func TestLocalOnlyChoosesFreeOrStops(t *testing.T) {
	c := config()
	c.Chains["ada"][core.TierOrchestrator] = Chain{OnFallback: Tell, Steps: []Step{
		{Provider: "a1", Model: "m"}, {Provider: "box", Model: "m"}}}
	r := open(t, c)
	for _, id := range []string{"a1", "box"} {
		r.of(id).checked, r.of(id).signedIn = time.Now(), true
	}
	spent := func(string, string, string) (float64, error) { return 0, nil }
	task := core.Task{Profile: "ada", Tier: core.TierOrchestrator,
		Spec: core.Spec{Goal: "g", Brief: "b", Budget: core.Budget{MaxTokens: 100000, MaxCostUSD: 5}, LocalOnly: true}}
	ch, err := r.Choose(task, core.TierOrchestrator, spent)
	if err != nil || ch.Provider != "box" {
		t.Fatalf("local-only choice = %+v, %v; want box", ch, err)
	}
	// Deep has no free step set up: plain refusal, no paid call.
	_, err = r.Choose(task, core.TierDeep, spent)
	var no *Unavailable
	if !errors.As(err, &no) || !strings.Contains(no.Why, "local only") {
		t.Fatalf("local-only deep: %v, want a plain local-only refusal", err)
	}
}
