package model

import (
	"strings"
	"testing"

	"zmora/internal/core"
)

// Title job opening carries no GOAL/RECORDS framing for a tiny model to
// title instead of the ask ("Record Title" for "hello").
func TestTitleOpeningHasNoFramingToTitle(t *testing.T) {
	j := &core.Job{Kind: core.JobTitle, Items: []core.JobItem{{ID: "r1", Text: "hello"}}}
	task := core.Task{Spec: core.Spec{Goal: core.JobGoal(core.JobTitle), Job: j, Tier: core.RoleTitle}}
	open := opening(task)
	if !strings.Contains(open, "THE PERSON SAID:\nhello") {
		t.Errorf("title opening = %q", open)
	}
	for _, bad := range []string{"RECORDS", "GOAL:", "[r1]"} {
		if strings.Contains(open, bad) {
			t.Errorf("title opening still carries %q: %q", bad, open)
		}
	}
	if sys := system(task, false); !strings.Contains(sys, "Say hello") {
		t.Error("title prompt should teach the greeting case")
	}
}

// The lead chat prompt says delegate everything, pictures included, and
// offers no work tools in prose or the native list.
func TestLeadChatPromptDelegatesEverything(t *testing.T) {
	sp := core.Spec{Chat: true, Goal: "show dogs", Brief: "show me images of dogs",
		Capabilities: []string{"read", "work", "web-read", core.ClassExternalRead, "memory"}, Trusted: true}
	sp.SetLead(true)
	task := core.Task{ID: "t1", Profile: "ada", Tier: core.TierOrchestrator, Spec: sp}
	sys := system(task, false)
	for _, want := range []string{"You hold no work tools", "producer (image_search, count 16 candidates", "reviewer on another lane", "[[gallery:drop=", "never a lone producer", "never commit/merge/land/deploy", "Delegate everything that is work", "never brief a web_get/browse/shell fallback", "needs no approval", "Do not recopy rows"} {
		if !strings.Contains(sys, want) {
			t.Errorf("lead prompt missing %q", want)
		}
	}
	for _, bad := range []string{"Tool image_search", "Tool shell", "Tool web_search", "just do"} {
		if strings.Contains(sys, bad) {
			t.Errorf("lead prompt still offers %q", bad)
		}
	}
	for _, f := range toolList(task) {
		switch f.name {
		case "delegate", "complete", "blocked":
		default:
			if core.ToolProblem(task, f.name) == "" && !strings.Contains("recall remember retract restore remind reminders notify_person platform task_timeline tool_catalogue skill_list plugin_list connector_list skill_revoke plugin_disable plugin_delete connector_remove site_unpublish connect_account passkey_check passkey_new", f.name) {
				t.Errorf("native tool list offers lead %s", f.name)
			}
		}
	}
}

// A trivial helper briefed to call image_search keeps it, in prose and
// the native list: the trim used to remove it, the helper blocked, and
// the orchestrator improvised an invented Wikimedia API address.
func TestTrivialHelperKeepsBriefNamedImageSearch(t *testing.T) {
	task := core.Task{ID: "t2", Profile: "ada", Tier: core.TierHelpers,
		Spec: core.Spec{Goal: "Return a photo gallery of dogs",
			Brief: "Call image_search once for photos of dogs. Return the gallery block exactly. No files.",
			Tier:  core.TierHelpers, ParentID: "p1", Scope: []string{"."},
			Output: core.ReadOnly, Verification: "The reply contains the gallery block returned by image_search.",
			Trusted: true, Capabilities: []string{"external-read"}}}
	if !trivialHelper(task) {
		t.Fatal("fixture is not a trivial helper")
	}
	found := false
	for _, f := range toolList(task) {
		if f.name == "image_search" {
			found = true
		}
		if f.name == "web_search" || f.name == "weather" {
			t.Errorf("unnamed trimmed tool %s came back", f.name)
		}
	}
	if !found {
		t.Error("native tool list has no image_search for an image_search brief")
	}
	if !strings.Contains(system(task, false), "Tool image_search") {
		t.Error("standing prose has no image_search for an image_search brief")
	}
}
