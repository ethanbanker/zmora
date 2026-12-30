package core

import (
	"fmt"
	"strings"
	"testing"
)

func batchTask(t *testing.T, ask ...string) Task {
	t.Helper()
	return must(t, Task{},
		ev(EvTaskCreated, Spec{Goal: "g", Brief: "b", Capabilities: []string{"read", "work", "web-read", "memory"},
			Budget: Budget{MaxTokens: 1000}}),
		ev(EvTaskDispatched, Dispatched{Tier: TierOrchestrator, Ask: ask}))
}

func askStep(t *testing.T, task Task, a Action) Task {
	t.Helper()
	req := Next(task).(CallModel).Request
	return must(t, task, ev(EvModelRequested, req),
		ev(EvModelResponded, ModelResponded{Step: req.Step, Attempt: req.Attempt, Action: a}))
}

func toolAsk(tool, input string) ToolAsk { return ToolAsk{Tool: tool, Input: raw(input)} }

// driveBatch plays the host: it records the order intents arrive in, starts
// what Next says to start, and when Next says to wait, finishes the started
// batch in reverse ask order — completion order must not matter. decide
// answers approval cards; "" approves.
func driveBatch(t *testing.T, task Task, decide func(Call) string) (Task, []string) {
	t.Helper()
	var order []string
	for range 100 {
		switch in := Next(task).(type) {
		case Emit:
			order = append(order, "emit:"+in.Type)
			task = must(t, task, ev(in.Type, in.Payload))
		case StartTool:
			order = append(order, "start:"+in.Call.Tool)
			task = must(t, task, ev(EvToolStarted, ToolStarted{CallID: in.Call.CallID, Hand: "h", Ledger: "l"}))
		case AwaitTool:
			batch := StartedBatch(task)
			if len(batch) == 0 {
				batch = []Call{in.Call}
			}
			for i := len(batch) - 1; i >= 0; i-- {
				order = append(order, "finish:"+batch[i].Tool)
				task = must(t, task, ev(EvToolFinished, ToolFinished{
					CallID: batch[i].CallID, State: "done", Output: "out-" + batch[i].Tool}))
			}
		case RequestApproval:
			order = append(order, "approve?:"+in.Call.Tool)
			c := in.Call
			a := Approval{CallID: c.CallID, Tool: c.Tool, Class: c.Class, Command: c.Command, Input: c.Input,
				Hash: ApprovalHash(c.Tool, c.Class, c.Command, c.Input)}
			task = must(t, task, ev(EvApprovalRequested, a))
			decision := Approve
			if decide != nil {
				decision = decide(c)
			}
			task = must(t, task, ev(EvApprovalDecided, Decided{CallID: c.CallID, Decision: decision,
				By: "ada", Shown: a.Hash, Hash: a.Hash}))
		case CallModel:
			return task, order
		default:
			t.Fatalf("unexpected intent %T", in)
		}
	}
	t.Fatal("did not settle")
	return task, order
}

func TestBatchReadsStartTogether(t *testing.T) {
	task := askStep(t, batchTask(t), Action{Kind: ActTool, Tool: "platform", Input: raw(`{}`),
		Also: []ToolAsk{toolAsk("web_get", `{"url":"https://example.com/a"}`), toolAsk("recall", `{"query":"x"}`)}})
	task, order := driveBatch(t, task, nil)
	want := "emit:tool.requested emit:tool.requested emit:tool.requested " +
		"start:platform start:web_get start:recall finish:recall finish:web_get finish:platform"
	if got := strings.Join(order, " "); got != want {
		t.Errorf("order:\n got %s\nwant %s", got, want)
	}
	calls := task.Steps[0].Calls()
	if len(calls) != 3 {
		t.Fatalf("%d calls", len(calls))
	}
	for i, tool := range []string{"platform", "web_get", "recall"} {
		if calls[i].Tool != tool || calls[i].Index != i || calls[i].Result == nil || calls[i].Result.Output != "out-"+tool {
			t.Errorf("call %d = %+v", i, calls[i])
		}
	}
	if calls[0].CallID == calls[1].CallID || calls[1].CallID == calls[2].CallID {
		t.Error("call ids collide")
	}
}

func TestBatchBarrierSerializes(t *testing.T) {
	task := askStep(t, batchTask(t), Action{Kind: ActTool, Tool: "platform", Input: raw(`{}`),
		Also: []ToolAsk{toolAsk("shell", `{"command":"ls"}`), toolAsk("recall", `{"query":"x"}`)}})
	_, order := driveBatch(t, task, nil)
	want := "emit:tool.requested emit:tool.requested emit:tool.requested " +
		"start:platform finish:platform start:shell finish:shell start:recall finish:recall"
	if got := strings.Join(order, " "); got != want {
		t.Errorf("order:\n got %s\nwant %s", got, want)
	}
}

func TestBatchApprovalIsPerCall(t *testing.T) {
	task := askStep(t, batchTask(t, ClassExternalRead), Action{Kind: ActTool, Tool: "web_get",
		Input: raw(`{"url":"https://example.com/a"}`),
		Also:  []ToolAsk{toolAsk("web_get", `{"url":"https://example.com/b"}`)}})
	decide := func(c Call) string {
		if strings.Contains(string(c.Input), "/a") {
			return Deny
		}
		return Approve
	}
	task, order := driveBatch(t, task, decide)
	if n := strings.Count(strings.Join(order, " "), "approve?:web_get"); n != 2 {
		t.Errorf("approval asked %d times, want once per call: %v", n, order)
	}
	calls := task.Steps[0].Calls()
	if calls[0].Result.State != DeniedState {
		t.Errorf("first call = %s, want denied", calls[0].Result.State)
	}
	if calls[1].Result.State != "done" {
		t.Errorf("second call = %s, want done: a denial must not lose the rest of the batch", calls[1].Result.State)
	}
	if task.Denials != 1 {
		t.Errorf("denials = %d", task.Denials)
	}
}

func TestBadBatchRunsNothing(t *testing.T) {
	cases := map[string]Action{
		"same call twice": {Kind: ActTool, Tool: "platform", Input: raw(`{}`),
			Also: []ToolAsk{toolAsk("platform", `{}`)}},
		"delegate mixed": {Kind: ActTool, Tool: "platform", Input: raw(`{}`),
			Also: []ToolAsk{toolAsk("delegate", `{"goal":"g"}`)}},
		"unknown tool": {Kind: ActTool, Tool: "platform", Input: raw(`{}`),
			Also: []ToolAsk{toolAsk("nope", `{}`)}},
		"bad input": {Kind: ActTool, Tool: "web_get", Input: raw(`{}`),
			Also: []ToolAsk{toolAsk("platform", `{}`)}},
		"complete with also": {Kind: ActComplete, Summary: "s", Evidence: raw(`{"x":1}`),
			Also: []ToolAsk{toolAsk("platform", `{}`)}},
	}
	many := Action{Kind: ActTool, Tool: "recall", Input: raw(`{"query":"0"}`)}
	for i := 1; i <= MaxBatch; i++ {
		many.Also = append(many.Also, toolAsk("recall", fmt.Sprintf(`{"query":"%d"}`, i)))
	}
	cases["too many"] = many
	for name, a := range cases {
		task := askStep(t, batchTask(t), a)
		in, ok := Next(task).(Emit)
		if !ok || in.Type != EvGateRefused {
			t.Errorf("%s: next = %T %v, want a refusal", name, Next(task), Next(task))
			continue
		}
		task = must(t, task, ev(in.Type, in.Payload))
		if task.Steps[0].Call != nil || len(task.Steps[0].Also) > 0 && task.Steps[0].Also[0] != nil {
			t.Errorf("%s: a call was requested despite the refusal", name)
		}
	}
}

func TestBatchLostReadDoesNotBlock(t *testing.T) {
	task := askStep(t, batchTask(t), Action{Kind: ActTool, Tool: "platform", Input: raw(`{}`),
		Also: []ToolAsk{toolAsk("recall", `{"query":"x"}`)}})
	for {
		switch in := Next(task).(type) {
		case AwaitTool:
			goto started
		case Emit:
			task = must(t, task, ev(in.Type, in.Payload))
		case StartTool:
			task = must(t, task, ev(EvToolStarted, ToolStarted{CallID: in.Call.CallID, Hand: "h", Ledger: "l"}))
		default:
			t.Fatalf("unexpected %T", in)
		}
	}
started:
	calls := task.Steps[0].Calls()
	task = must(t, task, ev(EvToolLost, ToolLost{CallID: calls[0].CallID, Reason: "hand gone"}))
	if task.State != StateRunning {
		t.Fatalf("state = %s, a lost read in a batch must not block the task", task.State)
	}
	task = must(t, task, ev(EvToolFinished, ToolFinished{CallID: calls[1].CallID, State: "done", Output: "ok"}))
	if _, ok := Next(task).(CallModel); !ok {
		t.Errorf("next = %T, want the next model call", Next(task))
	}
	if got := task.Steps[0].Calls()[0].Result; got == nil || got.State != "lost" {
		t.Errorf("lost call result = %+v", got)
	}
}

func TestBatchBudgetPreflight(t *testing.T) {
	task := batchTask(t)
	batch := askStep(t, task, Action{Kind: ActTool, Tool: "platform", Input: raw(`{}`),
		Also: []ToolAsk{toolAsk("recall", `{"query":"x"}`)}})
	batch.Usage.TokensOut = 1000 // the reply that asked for the batch spent the budget
	if in, ok := Next(batch).(Emit); !ok || in.Type != EvBudgetExceeded {
		t.Errorf("batch over budget: next = %T, want budget exceeded before any call starts", Next(batch))
	}
	single := askStep(t, task, Action{Kind: ActTool, Tool: "platform", Input: raw(`{}`)})
	single.Usage.TokensOut = 1000
	if in, ok := Next(single).(Emit); !ok || in.Type != EvToolRequested {
		t.Errorf("single call over budget: next = %T, want the old rule (it runs)", Next(single))
	}
}

func TestBatchMayHaveRunAndRerun(t *testing.T) {
	task := askStep(t, batchTask(t), Action{Kind: ActTool, Tool: "platform", Input: raw(`{}`),
		Also: []ToolAsk{toolAsk("shell", `{"command":"rm x"}`)}})
	// platform runs and finishes; shell starts and is lost.
	for {
		switch in := Next(task).(type) {
		case Emit:
			task = must(t, task, ev(in.Type, in.Payload))
		case StartTool:
			task = must(t, task, ev(EvToolStarted, ToolStarted{CallID: in.Call.CallID, Hand: "h", Ledger: "l"}))
		case AwaitTool:
			if in.Call.Tool == "shell" {
				task = must(t, task, ev(EvToolLost, ToolLost{CallID: in.Call.CallID, Reason: "gone"}))
				goto lost
			}
			task = must(t, task, ev(EvToolFinished, ToolFinished{CallID: in.Call.CallID, State: "done", Output: "ok"}))
		default:
			t.Fatalf("unexpected %T", in)
		}
	}
lost:
	if task.State != StateBlocked || task.Reason != ReasonMayHaveRun {
		t.Fatalf("state %s reason %s", task.State, task.Reason)
	}
	task = must(t, task, ev(EvTaskResolved, Resolved{Decision: ResolveRerun, By: "ada"}))
	task, _ = driveBatch(t, task, nil)
	calls := task.Steps[0].Calls()
	if calls[0].Result.Output != "ok" || calls[1].Result.State != "done" {
		t.Errorf("calls = %+v / %+v", calls[0].Result, calls[1].Result)
	}
}

func TestBatchKilledStopsEveryStartedCall(t *testing.T) {
	task := askStep(t, batchTask(t), Action{Kind: ActTool, Tool: "platform", Input: raw(`{}`),
		Also: []ToolAsk{toolAsk("recall", `{"query":"x"}`)}})
	for {
		if _, ok := Next(task).(AwaitTool); ok {
			break
		}
		switch in := Next(task).(type) {
		case Emit:
			task = must(t, task, ev(in.Type, in.Payload))
		case StartTool:
			task = must(t, task, ev(EvToolStarted, ToolStarted{CallID: in.Call.CallID, Hand: "h", Ledger: "l"}))
		}
	}
	if batch := StartedBatch(task); len(batch) != 2 {
		t.Fatalf("started batch = %d", len(batch))
	}
	task = must(t, task, ev(EvTaskKilled, Killed{By: "ada"}))
	if batch := StartedBatch(task); len(batch) != 2 {
		t.Fatalf("killed started batch = %d, want both stopped together", len(batch))
	}
	for range 2 {
		stop, ok := Next(task).(StopTool)
		if !ok {
			t.Fatalf("next = %T, want StopTool", Next(task))
		}
		task = must(t, task, ev(EvToolFinished, ToolFinished{CallID: stop.Call.CallID, State: Interrupted}))
	}
	if _, ok := Next(task).(Wait); !ok {
		t.Errorf("next = %T, want Wait", Next(task))
	}
}

func TestBatchCallMustMatchTheAsk(t *testing.T) {
	task := askStep(t, batchTask(t), Action{Kind: ActTool, Tool: "platform", Input: raw(`{}`),
		Also: []ToolAsk{toolAsk("recall", `{"query":"x"}`)}})
	in := Next(task).(Emit)
	task = must(t, task, ev(in.Type, in.Payload))
	// A forged second call, with an input the model never asked for.
	_, err := Apply(task, ev(EvToolRequested, ToolRequested{Step: 1, Index: 1, Attempt: 1,
		Tool: "recall", Input: raw(`{"query":"y"}`), Class: ClassRead, CallID: "forged"}))
	if err == nil {
		t.Error("a call that is not the ask entered the log")
	}
}
