package model

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"zmora/internal/core"
)

// fixtureTask is a long worker task: file reads, a heredoc write (the input
// carries the file), web fetches, platform checks, test runs.
func fixtureTask(steps int) core.Task {
	t := core.Task{ID: "t1", Profile: "ada", Tier: core.TierOrchestrator, State: core.StateRunning,
		Spec: core.Spec{Goal: "fix the thing", Brief: strings.Repeat("context about the work. ", 40),
			Scope: []string{"src"}, Output: "src/out.txt", Verification: "$ go test ./...",
			Capabilities: []string{"read", "work", "web-read", "memory"}}}
	for i := 1; i <= steps; i++ {
		var a core.Action
		var out string
		switch i % 5 {
		case 0:
			cmd := "cat > src/f.go <<'EOF'\n" + strings.Repeat("line of code here\n", 320) + "EOF"
			in, _ := json.Marshal(map[string]string{"command": cmd})
			a = core.Action{Kind: core.ActTool, Tool: "shell", Input: in}
		case 1:
			in, _ := json.Marshal(map[string]string{"command": fmt.Sprintf("sed -n '1,200p' src/f%d.go", i)})
			a = core.Action{Kind: core.ActTool, Tool: "shell", Input: in}
			out = strings.Repeat("package src // a line of the file\n", 120)
		case 2:
			a = core.Action{Kind: core.ActTool, Tool: "web_get", Input: json.RawMessage(`{"url":"https://example.com/docs"}`)}
			out = strings.Repeat("documentation text here. ", 160)
		case 3:
			a = core.Action{Kind: core.ActTool, Tool: "platform", Input: json.RawMessage(`{}`)}
			out = strings.Repeat(`{"version":"v0.2.10","provider":"x","model":"y"}`, 40)
		case 4:
			in, _ := json.Marshal(map[string]string{"command": "go test ./... 2>&1 | tail -50"})
			a = core.Action{Kind: core.ActTool, Tool: "shell", Input: in}
			out = strings.Repeat("ok  zmora/internal/core  0.123s\n", 60)
		}
		t.Steps = append(t.Steps, core.Step{N: i,
			Response: &core.ModelResponded{Step: i, Action: a},
			Call: &core.Call{ToolRequested: core.ToolRequested{Step: i, Tool: a.Tool, Input: a.Input, CallID: fmt.Sprintf("c%d", i)},
				State: core.CallFinished, Result: &core.ToolFinished{CallID: fmt.Sprintf("c%d", i), State: "done", Output: out, OutputSize: int64(len(out))}}})
	}
	return t
}

// Prompt composition, measured. Before the retune (history cap 200KB, no
// clipping, no dedup) this fixture carried: 15 steps 55.9KB of history,
// 40 steps 149.1KB, and shortening only triggered past 200KB with 120KB of
// summary material. The ceilings below hold the retune: earlier shortening
// (96KB), clipped inputs/outputs, deduped results, 60KB material.
func TestHistoryComposition(t *testing.T) {
	for _, n := range []int{15, 40, 80} {
		task := fixtureTask(n)
		steps, dropped := recent(task)
		hist := 0
		for _, s := range deduped(steps) {
			hist += len(asText(s))
		}
		upto, items := ToShorten(task, maxHistory)
		mat := 0
		for _, it := range items {
			mat += len(it.Text)
		}
		t.Logf("steps=%d system=%d history_shown=%d (%d steps, %d dropped) transcript=%d shorten_upto=%d material=%d",
			n, len(system(task, false)), hist, len(steps), dropped, len(transcript(task)), upto, mat)
		if hist > maxHistory {
			t.Errorf("steps=%d: history shown %d over the %d cap", n, hist, maxHistory)
		}
		if mat > maxMaterial+20_000 { // notes carried into the material, plus labels
			t.Errorf("steps=%d: summary material %d, want bounded near %d", n, mat, maxMaterial)
		}
	}
	// The fixture repeats itself, so clipping and dedup alone bring 40
	// steps from 149KB of history to well under the cap: no summary call
	// is needed at all. Steps that do not repeat still shorten, earlier
	// than the old 200KB cap, with bounded material.
	if got := len(transcript(fixtureTask(40))); got > 45_000 {
		t.Errorf("40-step transcript = %d, want under 45000 (was ~150000)", got)
	}
	unique := fixtureTask(0)
	for i := 1; i <= 40; i++ {
		out := strings.Repeat(fmt.Sprintf("unique line of step %d here\n", i), 140)
		unique.Steps = append(unique.Steps, core.Step{N: i,
			Response: &core.ModelResponded{Step: i, Action: core.Action{Kind: core.ActTool, Tool: "shell",
				Input: json.RawMessage(fmt.Sprintf(`{"command":"cat f%d"}`, i))}},
			Call: &core.Call{ToolRequested: core.ToolRequested{Step: i, Tool: "shell", CallID: fmt.Sprintf("u%d", i)},
				State: core.CallFinished, Result: &core.ToolFinished{CallID: fmt.Sprintf("u%d", i), State: "done", Output: out}}})
	}
	upto, items := ToShorten(unique, maxHistory)
	if upto == 0 {
		t.Error("40 unique steps: shortening did not trigger at the 96KB cap")
	}
	mat := 0
	for _, it := range items {
		mat += len(it.Text)
	}
	t.Logf("unique 40 steps: shorten upto=%d material=%d transcript=%d", upto, mat, len(transcript(unique)))
	if mat > maxMaterial+1000 {
		t.Errorf("summary material = %d, want at most ~%d", mat, maxMaterial)
	}
	if DefaultHistoryKB != 96 {
		t.Errorf("DefaultHistoryKB = %d, want 96", DefaultHistoryKB)
	}
}

func TestHistoryClipsInputsAndOutputs(t *testing.T) {
	task := fixtureTask(5) // step 5 is the heredoc write
	text := asText(task.Steps[4])
	if len(text) > 2600 {
		t.Errorf("heredoc step in history is %d bytes, want clipped near %d", len(text), historyInputMax)
	}
	if !strings.Contains(text, "shortened_in_history") {
		t.Error("clipped input does not say so")
	}
	big := core.Step{N: 1, Response: &core.ModelResponded{Action: core.Action{Kind: core.ActTool, Tool: "shell", Input: json.RawMessage(`{"command":"cat big"}`)}},
		Call: &core.Call{ToolRequested: core.ToolRequested{Tool: "shell"}, State: core.CallFinished,
			Result: &core.ToolFinished{State: "done", Output: strings.Repeat("x", 24_000)}}}
	if got := outcome(big); len(got) > historyOutputMax+300 {
		t.Errorf("24KB result in history is %d bytes, want clipped near %d", len(got), historyOutputMax)
	}
	// The step itself is not mutated by showing it.
	if len(task.Steps[4].Response.Action.Input) < 5000 {
		t.Error("asText mutated the recorded action")
	}
}

func TestHistoryDedupsIdenticalResults(t *testing.T) {
	task := fixtureTask(12) // steps 2, 7, 12 fetch the same page, same text
	tr := transcript(task)
	if n := strings.Count(tr, "documentation text here."); n > 170 {
		t.Errorf("identical web result carried %d copies worth, want one plus pointers", n/160)
	}
	if !strings.Contains(tr, "the same result as step 2, not repeated") {
		t.Error("no dedup pointer in transcript")
	}
}

func TestBatchOutcomeAndConversation(t *testing.T) {
	a := core.Action{Kind: core.ActTool, Tool: "platform", Input: json.RawMessage(`{}`),
		Also: []core.ToolAsk{{Tool: "recall", Input: json.RawMessage(`{"query":"x"}`)}}}
	s := core.Step{N: 3, Response: &core.ModelResponded{Action: a},
		Call: &core.Call{ToolRequested: core.ToolRequested{Tool: "platform"}, State: core.CallFinished,
			Result: &core.ToolFinished{State: "done", Output: "plat-out"}},
		Also: []*core.Call{{ToolRequested: core.ToolRequested{Tool: "recall", Index: 1}, State: core.CallFinished,
			Result: &core.ToolFinished{State: "failed", ExitCode: 1, Output: "recall-out"}}}}
	out := outcome(s)
	for _, want := range []string{"[1 of 2: platform]", "plat-out", "[2 of 2: recall]", "recall-out"} {
		if !strings.Contains(out, want) {
			t.Errorf("outcome lacks %q:\n%s", want, out)
		}
	}
	if strings.Index(out, "plat-out") > strings.Index(out, "recall-out") {
		t.Error("batch results out of ask order")
	}
	task := fixtureTask(0)
	task.Steps = []core.Step{s}
	msgs := conversation(task)
	var assistant *message
	results := 0
	for i := range msgs {
		if len(msgs[i].Calls) == 2 {
			assistant = &msgs[i]
		}
		if msgs[i].Role == "tool" {
			results++
			if len(msgs[i].CallID) != 9 {
				t.Errorf("tool call id %q is not nine characters", msgs[i].CallID)
			}
		}
	}
	if assistant == nil || results != 2 {
		t.Fatalf("conversation batch: assistant=%v tool results=%d", assistant != nil, results)
	}
}

func TestCombineActions(t *testing.T) {
	tool := func(name string) core.Action {
		return core.Action{Kind: core.ActTool, Tool: name, Input: json.RawMessage(`{}`)}
	}
	got := combineActions([]core.Action{tool("platform"), tool("recall"), tool("web_get")})
	if got.Tool != "platform" || len(got.Also) != 2 || got.Also[1].Tool != "web_get" {
		t.Errorf("combined = %+v", got)
	}
	if got := combineActions([]core.Action{tool("platform"), {Kind: core.ActComplete}}); got.Kind != core.ActInvalid {
		t.Errorf("complete in a batch = %s, want invalid", got.Kind)
	}
	var many []core.Action
	for range core.MaxBatch + 1 {
		many = append(many, tool("recall"))
	}
	if got := combineActions(many); got.Kind != core.ActInvalid {
		t.Errorf("over-cap batch = %s, want invalid", got.Kind)
	}
}

func TestParseCallsBatches(t *testing.T) {
	msg := json.RawMessage(`{"content":[
		{"type":"tool_use","name":"platform","input":{}},
		{"type":"text","text":"and"},
		{"type":"tool_use","name":"recall","input":{"query":"x"}}]}`)
	a := parseCalls(msg, nil)
	if a == nil || a.Tool != "platform" || len(a.Also) != 1 || a.Also[0].Tool != "recall" {
		t.Errorf("parseCalls = %+v", a)
	}
}

func TestReadStreamBatches(t *testing.T) {
	piece := func(idx int, name, args string) string {
		return fmt.Sprintf("data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":%d,\"function\":{\"name\":%q,\"arguments\":%q}}]}}]}\n\n", idx, name, args)
	}
	body := piece(0, "platform", "{}") + piece(1, "recall", `{"query":`) + piece(1, "", `"x"}`) +
		"data: {\"choices\":[{\"finish_reason\":\"tool_calls\",\"delta\":{}}]}\n\ndata: [DONE]\n\n"
	out, err := readStream(strings.NewReader(body), false)
	if err != nil {
		t.Fatal(err)
	}
	if out.calls != 2 || len(out.list) != 2 || out.list[1].name != "recall" || out.list[1].args != `{"query":"x"}` {
		t.Errorf("streamed = %+v", out)
	}
}

func TestBeforeShortenedRecord(t *testing.T) {
	task := fixtureTask(10)
	task.Asides = map[string]core.Aside{
		core.AsideHistory(0, 6): {Done: true, Used: "- did the first things"},
	}
	s := before(task, 0)
	for _, want := range []string{"STEPS 1 TO 6, SHORTENED", "did the first things",
		"counted from the timeline", "shell×", "never from these notes"} {
		if !strings.Contains(s, want) {
			t.Errorf("before() lacks %q:\n%s", want, s)
		}
	}
	// Notes from an earlier attempt are not reused after a retry.
	task.AttemptStart = 6
	if s := before(task, 0); strings.Contains(s, "did the first things") {
		t.Error("stale summary from a previous attempt was reused")
	}
}

func TestBatchGuidanceInPrompt(t *testing.T) {
	sys := system(fixtureTask(0), false)
	if !strings.Contains(sys, "Independent calls may be asked in the same reply") || !strings.Contains(sys, "never batch delegate") {
		t.Error("system prompt does not teach batching")
	}
	body, err := openAIBody(fixtureTask(0), core.ModelRequested{Model: "m", MaxTokens: 100}, "max_tokens", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `"parallel_tool_calls":true`) {
		t.Error("openai body does not enable parallel tool calls")
	}
	abody, err := anthropicBody(fixtureTask(0), core.ModelRequested{Model: "m", MaxTokens: 100})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(abody), `"disable_parallel_tool_use":false`) {
		t.Error("anthropic body still disables parallel tool use")
	}
}

// A batch step summed up: the material must keep every call, not only the
// ends of the whole step. Measured live Dec 30 (t_93d7f841c774): one step
// of eight shell calls, 63KB shown, was material of 4000 bytes — first and
// last call only — and the notes rebuilt the middle values from the
// brief's pattern instead of the outputs.
func TestShortenMaterialKeepsBatchCalls(t *testing.T) {
	task := fixtureTask(0)
	mk := func(n int, prefix string) core.Step {
		a := core.Action{Kind: core.ActTool, Tool: "shell", Input: json.RawMessage(`{"command":"x"}`)}
		s := core.Step{N: n, Response: &core.ModelResponded{Step: n, Action: a}}
		for i := 1; i <= 8; i++ {
			out := fmt.Sprintf("CODE-%s%d %d\n", prefix, i, 1000+i) + strings.Repeat("line of output here\n", 380)
			c := &core.Call{ToolRequested: core.ToolRequested{Step: n, Tool: "shell", CallID: fmt.Sprintf("%s%d", prefix, i)},
				State: core.CallFinished, Result: &core.ToolFinished{State: "done", Output: out, OutputSize: int64(len(out))}}
			if i == 1 {
				s.Call = c
			} else {
				a.Also = append(a.Also, core.ToolAsk{Tool: "shell", Input: json.RawMessage(`{"command":"x"}`)})
				s.Also = append(s.Also, c)
			}
		}
		s.Response.Action = a
		return s
	}
	task.Steps = []core.Step{mk(1, "A"), mk(2, "B")}
	upto, items := ToShorten(task, maxHistory)
	if upto != 1 || len(items) != 1 {
		t.Fatalf("ToShorten upto=%d items=%d, want 1 and 1", upto, len(items))
	}
	for i := 1; i <= 8; i++ {
		if !strings.Contains(items[0].Text, fmt.Sprintf("CODE-A%d %d", i, 1000+i)) {
			t.Errorf("material lost call %d of the batch step:\n%s", i, items[0].Text[:min(2000, len(items[0].Text))])
		}
	}
	if len(items[0].Text) > 16_500 {
		t.Errorf("material is %d bytes, want bounded near 16000", len(items[0].Text))
	}
}
