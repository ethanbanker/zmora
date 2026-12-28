package model

import (
	"strings"
	"testing"
	"time"

	"zmora/internal/core"
)

func TestClaudeFirstCallIsTheAction(t *testing.T) {
	say := func(name, input string) string {
		return `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"` + name + `","input":` + input + `}]}}` + "\n"
	}
	const (
		capped = `{"type":"result","subtype":"error_max_turns","is_error":true,"total_cost_usd":0.01,"usage":{"output_tokens":5}}`
		ok     = `{"type":"result","subtype":"success","usage":{"output_tokens":5}}`
		out    = `{"type":"result","subtype":"success","is_error":true,"api_error_status":401,"result":"login expired"}`
	)
	think := `{"type":"assistant","message":{"content":[{"type":"thinking","thinking":""}]}}` + "\n"
	for name, c := range map[string]struct{ in, kind, tool, reason string }{
		"by name":           {think + say("network_shell", `{"command":"x"}`) + capped, core.ActTool, "network_shell", ""},
		"structured":        {say("StructuredOutput", `{"kind":"tool","tool":"shell","input":{"command":"x"}}`) + ok, core.ActTool, "shell", ""},
		"first one counts":  {say("shell", `{"command":"x"}`) + say("StructuredOutput", `{"kind":"blocked","reason":"no such tool"}`) + ok, core.ActTool, "shell", ""},
		"complete by name":  {say("complete", `{"summary":"s"}`) + capped, core.ActComplete, "", ""},
		"unknown tool":      {say("Bash", `{"command":"x"}`) + capped, core.ActTool, "Bash", ""}, // the core refuses it
		"structured, empty": {say("StructuredOutput", `{}`) + capped, core.ActInvalid, "", "unreadable"},
		"in a layer":        {say("StructuredOutput", `{"input":{"kind":"complete","summary":"s"}}`) + capped, core.ActComplete, "", ""},
		"a tool's input":    {say("StructuredOutput", `{"kind":"tool","tool":"shell","input":{"command":"x"}}`) + ok, core.ActTool, "shell", ""},
		"unparsed":          {say("StructuredOutput", `{"__unparsedToolInput":{"raw":"{\"kind\": \"comp"}}`) + capped, core.ActInvalid, "", "unreadable"},
		"nothing":           {think + capped, core.ActInvalid, "", "no action"},
		"refused": {`{"type":"assistant","message":{"stop_reason":"refusal","content":[{"type":"text","text":"I won't do that."}]}}` + "\n" + ok,
			core.ActRefused, "", "I won't do that."},
		"refused, in the result":                 {`{"type":"result","subtype":"success","stop_reason":"refusal","result":"Declined."}`, core.ActRefused, "", "Declined."},
		"a model cannot refuse for the provider": {say("StructuredOutput", `{"kind":"refused","reason":"x"}`) + ok, core.ActInvalid, "", "unreadable"},
		"nor in its structured output":           {`{"type":"result","subtype":"success","structured_output":{"kind":"refused","reason":"x"}}`, core.ActInvalid, "", "no structured action"},
	} {
		rep, err := readClaude([]byte(c.in), structured(core.Task{}), "e1", "", time.Now())
		if err != nil || rep.Action.Kind != c.kind || rep.Action.Tool != c.tool || !strings.Contains(rep.Action.Reason, c.reason) {
			t.Errorf("%s: %+v %v", name, rep.Action, err)
		}
	}
	rep, _ := readClaude([]byte(say("mine", `{"input":{"a":1}}`)+capped), structured(core.Task{}), "e1", "", time.Now())
	if string(rep.Action.Input) != `{"input":{"a":1}}` {
		t.Errorf("a tool's own input was unpacked: %s", rep.Action.Input)
	}
	// A login problem still wins over whatever was said before it.
	if _, err := readClaude([]byte(say("shell", `{"command":"x"}`)+out), structured(core.Task{}), "e1", "", time.Now()); err == nil {
		t.Error("a logged-out reply was accepted")
	}
}

// Seen live: delegate called by name, with its list of tasks as text.
func TestListsSentAsTextAreUnpacked(t *testing.T) {
	task := core.Task{Spec: core.Spec{Capabilities: []string{core.ClassWork}}}
	for name, c := range map[string]struct{ tool, in, want string }{
		"tasks":          {"delegate", `{"tasks":"[{\"goal\":\"a\"}]"}`, `{"tasks":[{"goal":"a"}]}`},
		"already a list": {"delegate", `{"tasks": [1]}`, `{"tasks": [1]}`},
		"not JSON":       {"delegate", `{"scope":"src"}`, `{"scope":"src"}`},
		"text stays":     {"shell", `{"command":"[1,2]"}`, `{"command":"[1,2]"}`},
		"brief stays":    {"delegate", `{"brief":"{\"a\":1}"}`, `{"brief":"{\"a\":1}"}`},
	} {
		if got := string(unquote([]byte(c.in), structured(task)[c.tool])); got != c.want {
			t.Errorf("%s: %s", name, got)
		}
	}
}

// How to answer depends on the provider, whichever tier it serves.
func TestInstructionsFollowTheProvider(t *testing.T) {
	const hint = "not in your native tool list"
	for _, tier := range Tiers {
		x := core.Task{Tier: tier, Spec: core.Spec{Goal: "g", Capabilities: []string{"work"}}}
		if !strings.Contains(system(x, true), hint) || strings.Contains(system(x, false), hint) {
			t.Error(tier)
		}
	}
}
