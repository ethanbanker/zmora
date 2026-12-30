package model

import (
	"strings"
	"testing"
	"time"

	"zmora/internal/core"
)

// Display names: a chain step's display_name wins, the known heretic
// label is the default for qwen4-caldera, and the routing id is
// untouched either way.
func TestModelDisplayNames(t *testing.T) {
	c := config()
	c.Chains["ada"][core.TierHelpers] = Chain{OnFallback: Tell, Steps: []Step{
		{Provider: "box", Model: "qwen4-caldera", Temperature: f(0.1)},
		{Provider: "box", Model: "nine", DisplayName: "the small one", Temperature: f(0.1)},
	}}
	if got := c.ModelDisplay("box", "qwen4-caldera"); got != "qwen4-caldera (heretic)" {
		t.Errorf("default heretic label: %q", got)
	}
	if got := c.ModelDisplay("box", "nine"); got != "the small one" {
		t.Errorf("configured display name: %q", got)
	}
	if got := c.ModelDisplay("box", "other"); got != "other" {
		t.Errorf("plain model: %q", got)
	}
	st := c.Chains["ada"][core.TierHelpers].Steps[0]
	if st.Display() != "qwen4-caldera (heretic)" || st.Model != "qwen4-caldera" {
		t.Errorf("step display/id: %q %q", st.Display(), st.Model)
	}
	// A display name survives a config round trip, and an unusable
	// one is refused at load.
	r := open(t, c)
	if got := r.Config().Chains["ada"][core.TierHelpers].Steps[1].DisplayName; got != "the small one" {
		t.Errorf("display name after round trip: %q", got)
	}
	c.Chains["ada"][core.TierHelpers].Steps[1].DisplayName = strings.Repeat("x", 81)
	if err := c.check(); err == nil {
		t.Error("over-long display name accepted")
	}
}

// Sensitive work skips free/local steps on the worker tier too, so a
// chain falling through cannot hand it to the local model; ordinary
// work and an owner override still use them.
func TestSensitiveSkipsFreeSteps(t *testing.T) {
	c := config()
	// Worker: local first (the fallthrough shape), then subscription.
	c.Chains["ada"][core.TierOrchestrator] = Chain{OnFallback: Tell, Steps: []Step{
		{Provider: "box", Model: "qwen4-caldera", Temperature: f(0.1)},
		{Provider: "a1", Model: "sonnet"},
	}}
	c.Chains["ada"][core.TierHelpers] = Chain{OnFallback: Tell, Steps: []Step{
		{Provider: "box", Model: "qwen4-caldera", Temperature: f(0.1)},
	}}
	r := open(t, c)
	for _, id := range []string{"a1", "box"} {
		r.of(id).checked, r.of(id).signedIn = time.Now(), true
	}
	spent := func(string, string, string) (float64, error) { return 0, nil }
	task := core.Task{Profile: "ada", Tier: core.TierOrchestrator,
		Spec: core.Spec{Goal: "g", Brief: "SSN: 123-45-6789", Budget: core.Budget{MaxTokens: 100000}}}
	ch, err := r.Choose(task, core.TierOrchestrator, spent)
	if err != nil || ch.Model != "sonnet" || ch.Plan.Billing != Subscription {
		t.Fatalf("sensitive worker choice: %+v %v, want sonnet", ch, err)
	}
	// On the local tier there is nowhere else: a clear refusal.
	if _, err := r.Choose(task, core.TierHelpers, spent); err == nil ||
		!strings.Contains(err.Error(), "sensitive work is kept off local/free") {
		t.Fatalf("sensitive local choice err: %v", err)
	}
	// Pick (spill/seat affinity) refuses the free step too.
	if _, err := r.Pick(task, core.TierOrchestrator, 0, spent); err == nil {
		t.Fatal("sensitive Pick landed on the local step")
	}
	// Ordinary work uses the local step first, as before.
	task.Spec.Brief = "count the lines"
	if ch, err := r.Choose(task, core.TierOrchestrator, spent); err != nil || ch.Model != "qwen4-caldera" {
		t.Fatalf("ordinary worker choice: %+v %v", ch, err)
	}
	// Owner override: sensitive may run locally, consciously.
	task.Spec.Brief = "SSN: 123-45-6789"
	task.Spec.SensitiveLocalOK = true
	if ch, err := r.Choose(task, core.TierOrchestrator, spent); err != nil || ch.Model != "qwen4-caldera" {
		t.Fatalf("override worker choice: %+v %v", ch, err)
	}
}
