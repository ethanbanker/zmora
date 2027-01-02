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
	for _, want := range []string{"You hold no work tools", "delegate one worker to call image_search", "Delegate everything that is work"} {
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
