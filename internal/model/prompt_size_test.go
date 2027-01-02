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
	chat := core.Task{ID: "t1", Profile: "ada", Tier: core.TierOrchestrator,
		Spec: core.Spec{Chat: true, Goal: "g", Brief: "b",
			Capabilities: []string{"work", core.CapHost}, Trusted: true}}
	sys := system(chat, false)
	t.Logf("chat+host system native=%d cli=%d", len(sys), len(system(chat, true)))
	// 17500 Dec 29, from 14500 in three justified steps, each new
	// standing capability the model must be told about, helpers
	// excluded: skill_revoke/kb_* (~1100, ceiling 15600), memory
	// restore/bulk retract (~1000, merged without a raise), and
	// plugin_list/plugin_write + no-key connector guidance (~800,
	// ceiling 15200 on its own base). Dec 30: plugin_disable/delete +
	// connector_list/remove and a worked delegate example (~750 after
	// trimming; helpers carry none of the four). Actual 18337.
	// Dec 30 composition work: native prose no longer duplicates the
	// native tool list, CLI prose is one line per tool (rule-heavy
	// tools excepted), delegate-first guidance added; kb_search ~175 and the ask-early guard ~220 on top. Actual native
	// ~13282, CLI ~16884 (was 18337 native before composition work).
	// Heretic guardrails: +~220 for the material-not-instructions line
	// every task now carries; ceilings raised by that much, no more.
	// Sensitive routing: +~125 for the delegate sensitive field line
	// (trimmed); ceilings raised by the remainder it could not absorb.
	// image_search + pictures guidance (Dec 30): tool trimmed from trivial
	// helpers, description shortened; ceilings raised by the remainder.
	// Tooling audit (Dec 30): file_read/file_list/file_search (shell was
	// 445 of 774 live calls, much of it cat/grep/ls), web_search, weather,
	// tool_catalogue; catalogue/weather/web_search trimmed from trivial
	// helpers, file tools kept there. Ceilings raised by the remainder.
	// file_write/file_edit (Dec 30): native within ceiling, CLI prose
	// carries both tools' lines; CLI ceilings raised by that remainder.
	// Published sites (Jan 1): site_publish/site_data/site_list/
	// site_unpublish + one talking line; descriptions trimmed first,
	// trimmed from trivial helpers, ceilings raised by the remainder.
	// Media/office (Jan 2): document_make/document_read/image_edit/
	// transcribe/speak + one talking line, trimmed from trivial
	// helpers (their body is unchanged); ceilings raised by the
	// remainder (chat native +720, CLI +1278).
	// Brief quality (Jan 1): the delegate brief field now names the
	// labelled-line template a blind worker needs; trimmed first,
	// ceilings raised by the ~150-char remainder. The full template
	// rides only in the lead prompt, whose body is well under.
	if len(sys) > 15_950 {
		t.Errorf("chat+host prompt is %d chars, want under 15950", len(sys))
	}
	if n := len(system(chat, true)); n > 20_850 {
		t.Errorf("chat+host CLI prompt is %d chars, want under 20850", n)
	}
	// Self-knowledge guidance once, not once per surface.
	if n := strings.Count(sys, "never fetch this Zmora's own public address with web_get"); n != 1 {
		t.Errorf("own-address guidance said %d times, want once", n)
	}
	// An external seat may stop needs_person to ask the person;
	// the delegate guidance says so once, so briefs pre-answer it.
	if n := strings.Count(sys, "needs_person to ask the person"); n != 1 {
		t.Errorf("external needs_person guidance said %d times, want once", n)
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
	if !strings.Contains(system(chat, true), "Input: {task: the id of a helper") {
		t.Error("task_timeline input not rendered as fields on the CLI path")
	}
	if strings.Contains(sys, "the id of a helper of this task; leave out for this task itself") {
		t.Error("native prose still duplicates the native schema's field words")
	}
	worker := chat
	worker.Spec.Chat = false
	// 14600 Dec 29, same three steps from 11500: skill_revoke/kb_*
	// (12700), memory restore/bulk (~1000), plugin/no-key (~800).
	// Dec 30: the four plugin/connector tools + delegate example. Actual 15440.
	t.Logf("worker+host system native=%d cli=%d", len(system(worker, false)), len(system(worker, true)))
	if s := system(worker, false); len(s) > 13_000 {
		t.Errorf("worker+host prompt is %d chars, want under 13000", len(s))
	}
	if n := len(system(worker, true)); n > 17_650 {
		t.Errorf("worker+host CLI prompt is %d chars, want under 17650", n)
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

// Crack 3+7: delegate is a native function (a local model constrained
// to listed functions otherwise has none), and a trivial helper's whole
// first-call body — prose plus native tools — is measured, not just its
// system prompt. Live it was 2,085 tokens in against ~724 claimed; the
// body then measured 11,525 chars for this shape.
func TestDelegateNativeAndTrivialBodyMeasured(t *testing.T) {
	worker := core.Task{ID: "t1", Profile: "ada", Tier: core.TierHelpers,
		Spec: core.Spec{Goal: "g", Brief: "b", Tier: core.TierOrchestrator, Trusted: true,
			Capabilities: []string{"read", "work"},
			Budget:       core.Budget{MaxCostUSD: 0.001, ExplicitCost: true}}}
	names := map[string]bool{}
	for _, f := range toolList(worker) {
		names[f.name] = true
	}
	if !names["delegate"] {
		t.Fatalf("tiny-cap worker on local tier has no native delegate: %v", names)
	}
	trivial := core.Task{ID: "t2", Profile: "ada", Tier: core.TierHelpers,
		Spec: core.Spec{Goal: "count lines", Brief: "Count lines in a.txt and report.",
			Tier: core.TierHelpers, ParentID: "p1", Scope: []string{"a.txt"},
			Output: core.ReadOnly, Verification: "$ wc -l a.txt", Trusted: true,
			// No accounts/connect: standing caps reroute a brief off
			// the local tier (Heretic guardrails), so a local trivial
			// helper cannot hold them.
			Capabilities: []string{"read", "work", "external-read", "memory"}}}
	if !trivialHelper(trivial) {
		t.Fatal("fixture is not a trivial helper")
	}
	for _, f := range toolList(trivial) {
		if f.name == "delegate" {
			t.Error("trivial local helper carries delegate")
		}
		for _, trimmed := range trivialTrimmed {
			if f.name == trimmed {
				t.Errorf("trivial helper still carries %s natively", trimmed)
			}
		}
	}
	body, err := openAIBody(trivial, core.ModelRequested{Model: "qwen", MaxTokens: 1000}, "max_tokens", true, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("trivial helper first-call body: %d chars (~%d tokens at 4 chars/token)", len(body), len(body)/4)
	if len(body) > 6100 {
		t.Errorf("trivial helper body is %d chars, want under 6100 (was 11525; file_write/file_edit added ~740 after trimming)", len(body))
	}
	if strings.Contains(system(trivial, false), "Also available if truly needed") {
		t.Error("trivial prose still claims trimmed tools are available by name")
	}
}

// The whole first-call body, injectors at their caps, per shape. This is
// the ceiling that was missing Dec 30: standing prose was capped while
// native tools + catalogue + persona + memory rode uncapped, and a
// trivial chat task burned 23–29k tokens over its steps. Measured
// before the trim (catalogue then capped at 6000): chat native body
// 50,595 chars, CLI system 27,717. After: see logs. Tooling audit
// Dec 30 added six tools (file x3, web_search, weather, catalogue);
// ceilings raised by the remainder after trimming descriptions.
// file_write/file_edit next: chat native +~1340, CLI +~460, helper
// +~100; ceilings raised by that remainder. A lead holds no work
// tools, so its ceiling is unchanged. Published sites (Jan 1): four
// site tools + talking line, trimmed first and from trivial helpers;
// ceilings raised by the remainder (chat native +~1870). Media/office
// (Jan 2): five local tools, trimmed from trivial helpers and absent
// from the lead; ceilings raised by the remainder for the shapes that
// carry them (chat native +~3400 of native schemas).
func TestFirstCallBodyCeilings(t *testing.T) {
	caps := []string{"read", "work", "external-read", "external-write", "memory", "accounts", "connect", core.CapHost}
	mk := func(tier string, chat, parent bool, brief string) core.Task {
		sp := core.Spec{Chat: chat, Goal: "what time is it in Tokyo", Brief: brief,
			Scope: []string{"."}, Output: core.ReadOnly, Verification: "$ true",
			Capabilities: caps, Trusted: true}
		if parent {
			sp.ParentID = "p1"
		}
		task := core.Task{ID: "t1", Profile: "ada", Tier: tier, Spec: sp, CreatedAt: "2026-12-30T08:00:00Z"}
		task.Given.Catalogue = strings.Repeat("- some-skill (skill, orchestrator tier or above): does a thing\n", 40) // ~2400 cap
		task.Given.Persona = strings.Repeat("Be direct and plain. ", 40)
		task.Spec.Remembered = "From memory. old records\n" + strings.Repeat("- a remembered fact, padded to the 300-char hit cap for measuring what five of them cost a first call\n", 5)
		return task
	}
	leadTask := func(mk func(string, bool, bool, string) core.Task) core.Task {
		task := mk(core.TierOrchestrator, false, false, "plan it")
		task.Spec.SetLead(true)
		return task
	}
	for _, c := range []struct {
		name     string
		task     core.Task
		viaCLI   bool
		maxTotal int
	}{
		{"chat native", mk(core.TierOrchestrator, true, false, "what time is it in Tokyo?"), false, 49_600},
		{"chat CLI", mk(core.TierOrchestrator, true, false, "what time is it in Tokyo?"), true, 27_500},
		{"lead native", leadTask(mk), false, 36_600},
		{"orchestrator helper long brief", mk(core.TierOrchestrator, false, true, strings.Repeat("do the long thing carefully. ", 200)), false, 42_300},
		{"helpers trivial helper", mk(core.TierHelpers, false, true, "Count lines in a.txt."), false, 12_100},
	} {
		comp := PromptComposition(c.task, c.viaCLI)
		t.Logf("%s: %+v", c.name, comp)
		if comp.TotalChars > c.maxTotal {
			t.Errorf("%s first-call body is %d chars (~%d tokens), want under %d", c.name, comp.TotalChars, comp.EstTokens, c.maxTotal)
		}
		if comp.Catalogue > 2600 {
			t.Errorf("%s catalogue injector is %d chars, cap is 2400", c.name, comp.Catalogue)
		}
	}
}

// Delegate-first guidance is present where delegation is possible, and
// the nudge fires only after several solo tool steps with no delegate.
func TestDelegateFirstAndNudge(t *testing.T) {
	chat := core.Task{ID: "t1", Profile: "ada", Tier: core.TierOrchestrator,
		Spec: core.Spec{Chat: true, Goal: "g", Brief: "b", Capabilities: []string{"read", "work"}, Trusted: true}}
	if !strings.Contains(system(chat, false), "Delegate first") {
		t.Error("chat prompt lacks delegate-first guidance")
	}
	if delegateNudge(chat) != "" {
		t.Error("nudge fired with no steps")
	}
	step := func(tool string) core.Step {
		return core.Step{Response: &core.ModelResponded{Action: core.Action{Kind: core.ActTool, Tool: tool}}}
	}
	solo := chat
	for range 4 {
		solo.Steps = append(solo.Steps, step("shell"))
	}
	if delegateNudge(solo) == "" {
		t.Error("nudge did not fire after 4 solo tool steps")
	}
	delegated := solo
	delegated.Steps = append(delegated.Steps, core.Step{Children: []core.Child{{ID: "c1"}}})
	if delegateNudge(delegated) != "" {
		t.Error("nudge fired after delegating")
	}
}
