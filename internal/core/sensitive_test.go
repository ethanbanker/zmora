package core

import (
	"encoding/json"
	"strings"
	"testing"
)

// Approve-all/YOLO scope (suggestion 3): neither lifts root or
// broad-shell cards for a local/light child; owner chat/orchestrator
// and worker helpers keep the lifting; an always-allow cannot wave
// broad shapes for helpers either.
func TestModeScopeSmallHelper(t *testing.T) {
	broad := Approval{Tool: "shell", Class: ClassWork, Input: json.RawMessage(`{"command":"rm *"}`)}
	root := Approval{Tool: RootCommand, Class: ClassHost, Input: json.RawMessage(`{"command":"id"}`)}
	pay := Approval{Tool: "pay", Class: ClassSpend}
	ordinary := Approval{Tool: "shell", Class: ClassWork, Input: json.RawMessage(`{"command":"ls"}`)}
	smallChild := []Task{
		{Tier: TierHelpers, Spec: Spec{ParentID: "p"}},
		{Tier: TierSmall, Spec: Spec{ParentID: "p"}},
		{Spec: Spec{ParentID: "p", Tier: TierHelpers}}, // not dispatched yet: routes small
	}
	for _, task := range smallChild {
		for _, mode := range []string{ModeApproveAll, ModeYolo} {
			if ModeSaysForTask(mode, task, broad) {
				t.Errorf("%s lifts broad shell for small helper %+v", mode, task)
			}
			if ModeSaysForTask(mode, task, root) {
				t.Errorf("%s lifts root for small helper %+v", mode, task)
			}
		}
		// The rest of the mode still applies there: YOLO waives a
		// dedicated spend tool, approve-all covers ordinary shell.
		if !ModeSaysForTask(ModeYolo, task, pay) {
			t.Error("YOLO no longer waives spend for a small helper")
		}
		if !ModeSaysForTask(ModeApproveAll, task, ordinary) {
			t.Error("approve-all no longer covers ordinary shell for a small helper")
		}
		// No always-allow waves the broad shape through, helper or not.
		standing := Grant{Person: "ada", Scope: Scope{Tool: "shell", Class: ClassWork}}
		task.Profile = "ada"
		if standing.Covers(task, broad) {
			t.Error("standing shell always-allow covers rm * for a helper")
		}
		if _, ok := ScopeOf(broad); ok {
			t.Error("broad shell can be always-allowed")
		}
		if _, ok := ScopeOf(root); ok {
			t.Error("root can be always-allowed")
		}
	}
	// Owner chat/orchestrator scope and a worker helper keep lifting.
	for _, task := range []Task{
		{Tier: TierOrchestrator, Spec: Spec{Chat: true}},
		{Tier: TierHelpers, Spec: Spec{Chat: true}}, // owner's own chat, whatever serves it
		{Tier: TierOrchestrator, Spec: Spec{ParentID: "p"}},
		{Tier: TierDeep, Spec: Spec{ParentID: "p"}},
	} {
		for _, mode := range []string{ModeApproveAll, ModeYolo} {
			if !ModeSaysForTask(mode, task, broad) || !ModeSaysForTask(mode, task, root) {
				t.Errorf("%s no longer lifts root/broad for %+v", mode, task)
			}
		}
	}
}

func sensitiveSpec(goal, brief string) Spec {
	return Spec{Goal: goal, Brief: brief, Tier: TierHelpers, Output: ReadOnly,
		Scope: []string{"."}, Verification: "$ true", Capabilities: []string{"read"}}
}

// The classifier catches carried material, not mentions of it.
func TestSensitiveClassifier(t *testing.T) {
	sensitive := []string{
		"Use password: hunter2x to sign in and report the balance",
		"the api_key=abc123def456 goes in the header",
		"rotate sk-abcdefghijklmnopqrstuvwxyz0123456789",
		"token ghp_abcdefghijklmnopqrstuvwxyz0123456789",
		"-----BEGIN OPENSSH PRIVATE KEY-----",
		"Authorization: Bearer abcdefghijklmnopqrstuvwxyz0123456789",
		"SSN: 123-45-6789, check the claim",
		"her date of birth is March 3, 1990; verify eligibility",
		"bank account number 123456789 at routing number 021000021",
		"card 4242 4242 4242 4242 expires soon",
		"IBAN DE89 3704 0044 0532 0130 00 for the refund",
		"medical record number MR-123456, summarise the visit",
		"passport number X1234567 for the booking",
	}
	for _, brief := range sensitive {
		if why := SensitiveReason(sensitiveSpec("task", brief)); why == "" {
			t.Errorf("not sensitive: %q", brief)
		} else if strings.Contains(why, "hunter2") || strings.Contains(why, "4242") {
			t.Errorf("reason quotes the material: %q", why)
		}
	}
	ordinary := []string{
		"Add a password field with a show/hide toggle",
		"password is required on the signup form; validate it",
		"Validate credit card numbers with the Luhn check",
		"the medical records page lists patients; fix its pagination",
		"count the tokens in the transcript and total the cost",
		"git log shows commit 5c90ee4 from 2026-12-30; summarise it",
		"call the office at 555-123-4567 or mail ada@example.com",
		"the account number field should accept 8 digits",
		"date of birth is a required field on the intake form",
		"order 1234 5678 9012 3456 shipped yesterday", // fails Luhn
		"rename the token counter and the secret-scanning job",
		"IBAN validation: reject a bad checksum",
		"extract the totals from each invoice row",
	}
	for _, brief := range ordinary {
		if why := SensitiveReason(sensitiveSpec("task", brief)); why != "" {
			t.Errorf("ordinary brief flagged (%s): %q", why, brief)
		}
	}
}

// Sensitive briefs reroute to worker visibly; ordinary ones stay
// local; the owner override keeps local and says so; a model-written
// override on a child does not count.
func TestSensitiveRouting(t *testing.T) {
	// Flag, asked local.
	sp := sensitiveSpec("check the claim", "Read the claim file.")
	sp.Sensitive = true
	if tier, why := Route(sp); tier != TierOrchestrator || !strings.Contains(why, "marked sensitive") {
		t.Errorf("flagged local: %s %q", tier, why)
	}
	// Classifier, auto shape that would run local (a $ check).
	sp = sensitiveSpec("check the claim", "SSN: 123-45-6789 in the file.")
	sp.Tier = TierAuto
	if tier, why := Route(sp); tier != TierOrchestrator || !strings.Contains(why, "sensitive work does not run on a local/small model") {
		t.Errorf("classified auto: %s %q", tier, why)
	}
	// Light too.
	sp.Tier = TierSmall
	if tier, _ := Route(sp); tier != TierOrchestrator {
		t.Errorf("classified light: %s", tier)
	}
	// Ordinary stays local.
	sp = sensitiveSpec("count lines", "Count lines in a.txt.")
	if tier, why := Route(sp); tier != TierHelpers || strings.Contains(why, "sensitive") {
		t.Errorf("ordinary local: %s %q", tier, why)
	}
	// Explicit worker keeps worker, reason notes sensitive.
	sp.Sensitive, sp.Tier = true, TierOrchestrator
	if tier, why := Route(sp); tier != TierOrchestrator || !strings.Contains(why, "kept off local/small") {
		t.Errorf("sensitive worker: %s %q", tier, why)
	}
	// Owner override on a top-level brief: stays local, named.
	sp = sensitiveSpec("check the claim", "SSN: 123-45-6789 in the file.")
	sp.SensitiveLocalOK = true
	if tier, why := Route(sp); tier != TierHelpers || !strings.Contains(why, "owner override") {
		t.Errorf("owner override: %s %q", tier, why)
	}
	// The same field on a child (model-written) does not count.
	sp.ParentID = "p"
	if tier, _ := Route(sp); tier != TierOrchestrator {
		t.Errorf("child override honoured: %s", tier)
	}
	// A lock / local-only is the owner's conscious choice too.
	sp.LockedProvider, sp.LockedModel = "steam", "qwen4-caldera"
	if tier, why := Route(sp); tier != TierHelpers || !strings.Contains(why, "owner override") {
		t.Errorf("locked override: %s %q", tier, why)
	}
	// Brief parsing accepts the fields, rejects typos of them.
	parsed, bad := ParseBrief(json.RawMessage(`{"goal":"g","brief":"b","sensitive":true,"sensitive_local_ok":true}`))
	if len(bad) > 0 || !parsed.Sensitive || !parsed.SensitiveLocalOK {
		t.Errorf("parse sensitive brief: %+v %v", parsed, bad)
	}
	if _, bad := ParseBrief(json.RawMessage(`{"goal":"g","brief":"b","sensitiv":true}`)); len(bad) == 0 {
		t.Error("typo field accepted")
	}
	// Small-suitable and budget fallthrough respect it too.
	sp = sensitiveSpec("check", "SSN: 123-45-6789")
	if ok, _ := SmallSuitable(sp, TierHelpers); ok {
		t.Error("sensitive brief is small-suitable")
	}
	task := Task{State: StateBlocked, Reason: ReasonBudget, Tier: TierOrchestrator, Spec: sp}
	if down := BudgetDownTo(task); down != "" {
		t.Errorf("sensitive budget fallthrough to %s", down)
	}
	task.Spec.SensitiveLocalOK = true
	if down := BudgetDownTo(task); down != TierHelpers {
		t.Errorf("override budget fallthrough: %q", down)
	}
}

// Display labels: the heretic build says so; other ids are untouched.
func TestModelDisplayName(t *testing.T) {
	if got := ModelDisplayName("qwen4-caldera"); got != "qwen4-caldera (heretic)" {
		t.Errorf("heretic label: %q", got)
	}
	if got := ModelDisplayName("qwen3.5-9b-swarm"); got != "qwen3.5-9b-swarm" {
		t.Errorf("plain label: %q", got)
	}
}
