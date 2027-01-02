package core

import (
	"encoding/json"
	"strings"
	"testing"
)

// The orchestrator holds no work tools (Ethan, Jan 1 2027): it fetched dog
// pictures itself because Inside tools bypassed the old lead denial. Every
// work tool is refused for a lead; only delegate and the harness/person
// exceptions pass.
func TestLeadHoldsNoWorkTools(t *testing.T) {
	sp := Spec{Goal: "show dogs", Brief: "show me images of dogs", Chat: true,
		Capabilities: []string{"read", "work", "web-read", ClassExternalRead, ClassExternalWrite, CapAccounts, CapHost, CapConnect, "memory"}}
	sp.SetLead(true)
	lead := Task{Spec: sp, Tier: TierOrchestrator}
	for _, tool := range []string{"shell", "network_shell", "file_read", "file_list", "file_search",
		"file_write", "file_edit", "web_get", "web_search", "weather", "image_search",
		Browse, BrowseAct, "note_list", "note_read", "note_write", "kb_read", "kb_write",
		"skill_write", "plugin_write", "site_publish", "site_data", "mail_list", "calendar_list"} {
		if p := ToolProblem(lead, tool); p == "" {
			t.Errorf("lead may use %s; it must delegate", tool)
		}
	}
	for _, tool := range []string{"delegate", "recall", "remember", "remind", "reminders",
		"notify_person", "platform", "task_timeline", "tool_catalogue", ConnectAccount} {
		if p := ToolProblem(lead, tool); p != "" {
			t.Errorf("lead may not use %s: %s", tool, p)
		}
	}
	for _, x := range ToolsFor(lead) {
		if !leadMayUse(x.Name) {
			t.Errorf("lead tool list offers %s", x.Name)
		}
	}
	// A worker is unchanged.
	worker := Task{Spec: Spec{Goal: "x", Brief: "y", Capabilities: sp.Capabilities}, Tier: TierHelpers}
	if p := ToolProblem(worker, "image_search"); p != "" {
		t.Errorf("worker image_search: %s", p)
	}
}

// One-word briefs came back "Record Title" from the 2B side model; the
// gate refuses meta titles so it tries again, and old ones display as
// what was said.
func TestTitleGateRefusesMetaTitles(t *testing.T) {
	j := Job{Kind: JobTitle, Items: []JobItem{{ID: "r1", Text: "hello"}}}
	for _, title := range []string{"Record Title", "Give the task in the record a title", "Record Data"} {
		ev, _ := json.Marshal(TitleAnswer{Title: title})
		if bad := j.Problems(ev); len(bad) == 0 {
			t.Errorf("title %q accepted for brief hello", title)
		}
	}
	ev, _ := json.Marshal(TitleAnswer{Title: "Say hello"})
	if bad := j.Problems(ev); len(bad) != 0 {
		t.Errorf("Say hello refused: %v", bad)
	}
	// Meta words the person used are fine.
	j.Items[0].Text = "fix the task list sorting"
	ev, _ = json.Marshal(TitleAnswer{Title: "Fix the task list"})
	if bad := j.Problems(ev); len(bad) != 0 {
		t.Errorf("task list title refused: %v", bad)
	}
}

func TestDisplayGoalRepairsMetaTitles(t *testing.T) {
	for brief, want := range map[string]string{
		"hello": "Say hello", "thanks!": "Say thanks", "what can you do": "what can you do",
	} {
		sp := Spec{Goal: "Record Title", Brief: brief, Chat: true}
		if got := DisplayGoal(sp); got != want {
			t.Errorf("DisplayGoal(%q) = %q, want %q", brief, got, want)
		}
	}
	sp := Spec{Goal: "Fix the wifi", Brief: "fix my wifi", Chat: true}
	if got := DisplayGoal(sp); got != "Fix the wifi" {
		t.Errorf("good title changed: %q", got)
	}
	if !strings.Contains(DisplayGoal(Spec{Goal: "Record Title", Brief: "hello"}), "hello") {
		t.Error("repaired title should say hello")
	}
}

// Ordinary image_search never cards, even untrusted with external-read
// in the ask list: a card is what sent a helper inventing addresses.
func TestImageSearchNeedsNoApproval(t *testing.T) {
	task := Task{Tier: TierHelpers, Ask: []string{ClassExternalRead},
		Spec: Spec{ParentID: "p", Capabilities: []string{ClassExternalRead}}}
	call := ToolRequested{Tool: "image_search", Class: ClassExternalRead,
		Input: json.RawMessage(`{"query":"dogs"}`)}
	if CallNeedsApproval(task, call) {
		t.Error("ordinary image_search carded")
	}
}
