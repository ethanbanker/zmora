package core

import (
	"strings"
	"testing"
)

// Provenance keys on the serving model of the latest reply, not the tier
// label: a worker-tier task served by the free local model on fallback
// is free-authored, and unknown billing never counts as paid.
func TestAuthoringProvenance(t *testing.T) {
	task := Task{Tier: TierOrchestrator, Steps: []Step{
		{N: 1, Provider: "claude-code", Billing: BillingSubscription, Response: &ModelResponded{Step: 1, Model: "claude-sonnet"}},
		{N: 2, Provider: "steam-engine", Billing: BillingFree, Response: &ModelResponded{Step: 2, Model: "qwen4-caldera"}},
	}}
	p := task.Authoring()
	if p.Provider != "steam-engine" || p.Model != "qwen4-caldera" || !p.Free() || p.Paid() {
		t.Fatalf("authoring = %+v", p)
	}
	if plain := p.Plain(); !strings.Contains(plain, "qwen4-caldera") || !strings.Contains(plain, "free/local") {
		t.Error(plain)
	}
	paid := Provenance{Provider: "claude-code", Model: "claude-sonnet", Billing: BillingSubscription}
	if !paid.Paid() || !strings.Contains(paid.Plain(), "paid") {
		t.Error(paid)
	}
	if (Provenance{}).Paid() || (Provenance{Model: "mystery"}).Paid() {
		t.Error("unknown billing must not count as paid")
	}
	if (Provenance{}).Plain() != "" {
		t.Error("grandfathered provenance says nothing")
	}
	if got := CleanProvenance(Provenance{Provider: "a\nb", Model: "m", Billing: "barter"}); got.Provider != "a b" || got.Billing != "" {
		t.Errorf("clean = %+v", got)
	}
	if got := (Task{}).Authoring(); got.Known() {
		t.Errorf("no reply, no author: %+v", got)
	}
}

// The latest judge answer is the verdict a parent sees, with its reasons
// and model; an earlier fail does not brand a rewrite that passed.
func TestJudgeVerdictLatest(t *testing.T) {
	task := Task{Asides: map[string]Aside{
		"judge/2": {Done: true, Pass: false, Used: "not what was asked", Model: "claude-sonnet"},
		"judge/5": {Done: true, Pass: true, Used: "matches the brief", Model: "claude-sonnet"},
		"title":   {Done: true, Used: "a title"},
	}}
	if v, why, model := task.JudgeVerdict(); v != JudgedPass || why != "matches the brief" || model != "claude-sonnet" {
		t.Errorf("%q %q %q", v, why, model)
	}
	task.Asides["judge/7"] = Aside{Done: true, Error: "provider down"}
	if v, why, _ := task.JudgeVerdict(); v != JudgedCouldNot || why != "provider down" {
		t.Errorf("%q %q", v, why)
	}
	if v, _, _ := (Task{}).JudgeVerdict(); v != "" {
		t.Errorf("unjudged verdict %q", v)
	}
}
