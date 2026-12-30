package model

import (
	"encoding/json"
	"strings"
	"testing"

	"zmora/internal/core"
)

// The standing prompt is paid on every step. Dec 29 it was ~14.9k chars
// (~3.7k tokens) for a chat task with host tools, with the platform/host
// guidance said three times and raw JSON schemas for every tool input. These
// ceilings keep the dedup (and the token-waste guidance it paid for) from
// quietly growing back.
func TestPromptSizeAndDedup(t *testing.T) {
	chat := core.Task{ID: "t1", Profile: "ada", Tier: core.TierWorker,
		Spec: core.Spec{Chat: true, Goal: "g", Brief: "b",
			Capabilities: []string{"work", core.CapHost}, Trusted: true}}
	sys := system(chat, false)
	// 17500 Dec 29, from 14500 in three justified steps, each new
	// standing capability the model must be told about, helpers
	// excluded: skill_revoke/kb_* (~1100, ceiling 15600), memory
	// restore/bulk retract (~1000, merged without a raise), and
	// plugin_list/plugin_write + no-key connector guidance (~800,
	// ceiling 15200 on its own base). Actual 17408.
	if len(sys) > 17_500 {
		t.Errorf("chat+host prompt is %d chars, want under 17500 (was 14924 before dedup)", len(sys))
	}
	// Self-knowledge guidance once, not once per surface.
	if n := strings.Count(sys, "never fetch this Zmora's own public address with web_get"); n != 1 {
		t.Errorf("own-address guidance said %d times, want once", n)
	}
	// Token-waste guidance present.
	for _, want := range []string{"never shell out to echo a sum", "do not inspect your own task step by step"} {
		if !strings.Contains(sys, want) {
			t.Errorf("prompt lacks token-waste guidance %q", want)
		}
	}
	// Inputs are field lists, not raw schemas.
	if strings.Contains(sys, `"properties"`) {
		t.Error("prompt still carries raw JSON input schemas")
	}
	if !strings.Contains(sys, "Input: {task: the id of a helper") {
		t.Error("task_timeline input not rendered as fields")
	}
	worker := chat
	worker.Spec.Chat = false
	// 14600 Dec 29, same three steps from 11500: skill_revoke/kb_*
	// (12700), memory restore/bulk (~1000), plugin/no-key (~800).
	// Actual 14511.
	if s := system(worker, false); len(s) > 14_600 {
		t.Errorf("worker+host prompt is %d chars, want under 14600 (was 11686)", len(s))
	}
}

func TestInputWords(t *testing.T) {
	raw := json.RawMessage(`{"type":"object","properties":{"b":{"type":"number","description":"bee"},"a":{"type":"string","description":"aye"}},"required":["a"]}`)
	if got := inputWords(raw); got != "{a (required): aye; b (number): bee}" {
		t.Errorf("inputWords = %q", got)
	}
	if got := inputWords(json.RawMessage(`{"type":"object","properties":{},"required":[]}`)); got != "{}" {
		t.Errorf("empty inputWords = %q", got)
	}
	nested := json.RawMessage(`{"type":"object","properties":{"x":{"type":"object"}}}`)
	if got := inputWords(nested); got != string(nested) {
		t.Errorf("nested schema not kept as written: %q", got)
	}
}
