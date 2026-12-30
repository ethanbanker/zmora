package model

import (
	"encoding/json"
	"strings"
	"testing"

	"zmora/internal/core"
)

// The agent must ask the harness about itself, not fetch its own public
// address (which needs a sign-in and 403s), and a stale summary must not be
// shown back to it to copy.
func TestPromptGuidesToPlatformToolsAndHidesStaleSummary(t *testing.T) {
	task := core.Task{ID: "t1", Profile: "ada", Tier: core.TierOrchestrator,
		Spec: core.Spec{Goal: "g", Brief: "b", Capabilities: []string{"work", core.CapHost}, Trusted: true}}
	sys := system(task, false)
	for _, want := range []string{"platform", "task_timeline", "never fetch this Zmora's own public address with web_get"} {
		if !strings.Contains(sys, want) {
			t.Fatalf("system prompt lacks %q", want)
		}
	}
	if core.ToolProblem(task, "platform") != "" || core.ToolProblem(task, "task_timeline") != "" {
		t.Fatal("a worker task cannot use the platform tools")
	}
	small := task
	small.Tier = core.TierHelpers
	if core.ToolProblem(small, "platform") == "" {
		t.Fatal("a local worker was given the platform tool")
	}
	task.Steps = []core.Step{{N: 1, Stale: true, Refused: []string{core.StaleSummary},
		Response: &core.ModelResponded{Step: 1, Action: core.Action{Kind: core.ActComplete,
			Summary:  "On v0.2.6; I can't tell which provider ran.",
			Evidence: json.RawMessage(`{"command":"true"}`)}}}}
	text := transcript(task)
	if strings.Contains(text, "v0.2.6") || strings.Contains(text, "can't tell which provider") {
		t.Fatalf("stale summary shown back to the model:\n%s", text)
	}
	if !strings.Contains(text, "thrown away") || !strings.Contains(text, "platform and task_timeline") {
		t.Fatalf("transcript does not say to rewrite from the record:\n%s", text)
	}
}
