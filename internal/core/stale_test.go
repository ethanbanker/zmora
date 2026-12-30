package core

import (
	"strings"
	"testing"
)

// The live failure: a summary composed before a block (naming the old
// version, unable to say which provider ran) was emitted verbatim after a
// retry, because resuming in place kept the completing step and nothing
// asked the model again. Now the words are stale: the gate and verification
// still prove the work, then the step is refused and the final answer is
// written again.
func TestStaleSummaryIsRewrittenAfterRetry(t *testing.T) {
	task := must(t, Task{},
		ev(EvTaskCreated, Spec{Goal: "g", Brief: "b", Capabilities: []string{"work"}, Verification: "$ true"}),
		ev(EvTaskDispatched, Dispatched{Tier: TierOrchestrator}))
	old := Action{Kind: ActComplete, Summary: "On v0.2.6; I can't tell you which provider or model ran each one.",
		Evidence: raw(`{"command":"true","result":"exit 0"}`)}
	task = answer(t, task, old)
	if _, ok := Next(task).(CheckArtifacts); !ok {
		t.Fatalf("want an artifact check, got %T", Next(task))
	}
	// The check could not run (the mount bug): blocked with the summary composed.
	task = must(t, task, ev(EvTaskBlocked, Blocked{Reason: ReasonGate, Detail: "mounts could not be made private"}))
	// The person updates Zmora and retries.
	task = must(t, task, ev(EvTaskResolved, Resolved{Decision: ResolveRetry, By: "ada"}))
	if !task.Steps[0].Stale {
		t.Fatal("the pre-block summary was not marked stale on retry")
	}
	// Gate, then the verification shell runs and passes.
	task = must(t, task, ev(EvGateChecked, GateChecked{Step: 1}))
	task = verify(t, task, 1)
	// Not completed with the old words: refused as stale, and it is not a
	// refusal counted against the model.
	e, ok := Next(task).(Emit)
	if !ok || e.Type != EvGateRefused {
		t.Fatalf("want the stale step refused, got %T %+v", Next(task), Next(task))
	}
	task = must(t, task, ev(e.Type, e.Payload))
	if task.Refusals != 0 || task.State != StateRunning {
		t.Fatalf("stale refusal counted or blocked: %s, %d refusals", task.State, task.Refusals)
	}
	if _, ok := Next(task).(CallModel); !ok {
		t.Fatalf("want the model asked again, got %T", Next(task))
	}
	// The rewritten answer completes, with the new words only.
	fresh := Action{Kind: ActComplete, Summary: "On v0.2.8; the helpers ran local, the parent on Sonnet.",
		Evidence: old.Evidence}
	task = answer(t, task, fresh)
	task = must(t, task, ev(EvGateChecked, GateChecked{Step: 2}))
	task = verify(t, task, 2)
	task = settlePure(t, task)
	if task.State != StateDone || task.Result == nil {
		t.Fatalf("got %s", task.State)
	}
	if strings.Contains(task.Result.Summary, "v0.2.6") || !strings.Contains(task.Result.Summary, "v0.2.8") {
		t.Fatalf("summary %q", task.Result.Summary)
	}
}

// verify runs the harness's verification call of a completing step to a pass.
func verify(t *testing.T, task Task, step int) Task {
	t.Helper()
	e, ok := Next(task).(Emit)
	if !ok || e.Type != EvToolRequested {
		t.Fatalf("want the verification requested, got %T %+v", Next(task), Next(task))
	}
	task = must(t, task, ev(e.Type, e.Payload))
	call := task.Steps[len(task.Steps)-1].Call
	if call == nil || !call.Verify || call.Step != step {
		t.Fatalf("call %+v", call)
	}
	return must(t, task,
		ev(EvToolStarted, ToolStarted{CallID: call.CallID, Hand: "h", Ledger: "l"}),
		ev(EvToolFinished, ToolFinished{CallID: call.CallID, State: "done", ExitCode: 0, Output: "ok"}))
}

// When rewriting the stale summary fails, the deterministic record may
// complete the task — but only with the stale step's own evidence and files,
// and only once its work passed the gate and the verification.
func TestStaleProvenFallbackGate(t *testing.T) {
	task := must(t, Task{},
		ev(EvTaskCreated, Spec{Goal: "g", Brief: "b", Capabilities: []string{"work"}, Verification: "$ true", Scope: []string{"."}}),
		ev(EvTaskDispatched, Dispatched{Tier: TierOrchestrator}))
	old := Action{Kind: ActComplete, Summary: "old words", Evidence: raw(`{"command":"true"}`), Artifacts: []string{"x"}}
	task = answer(t, task, old)
	task = must(t, task, ev(EvTaskBlocked, Blocked{Reason: ReasonHand, Detail: "nothing was started"}))
	task = must(t, task, ev(EvTaskResolved, Resolved{Decision: ResolveRetry, By: "ada"}))
	// Before the gate and verification pass, no deterministic completion.
	if _, ok := StaleProven(task); ok {
		t.Fatal("stale work counted as proven before its checks")
	}
	if _, err := Apply(task, ev(EvTaskCompleted, Completed{Summary: "record", Evidence: old.Evidence, Artifacts: old.Artifacts})); err == nil {
		t.Fatal("deterministic completion entered the log before the checks")
	}
	task = must(t, task, ev(EvGateChecked, GateChecked{Step: 1}))
	task = verify(t, task, 1)
	proven, ok := StaleProven(task)
	if !ok || proven.Summary != "old words" {
		t.Fatalf("proven %+v %v", proven, ok)
	}
	e := Next(task).(Emit)
	task = must(t, task, ev(e.Type, e.Payload)) // refused as stale; the model is asked again
	// Different evidence may not ride in on the stale step's checks.
	if _, err := Apply(task, ev(EvTaskCompleted, Completed{Summary: "record", Evidence: raw(`{"command":"other"}`), Artifacts: old.Artifacts})); err == nil {
		t.Fatal("completion with other evidence entered the log")
	}
	done := must(t, task, ev(EvTaskCompleted, Completed{Summary: "the harness's record", Evidence: old.Evidence, Artifacts: old.Artifacts}))
	if done.State != StateDone || done.Result.Summary != "the harness's record" {
		t.Fatalf("got %s %+v", done.State, done.Result)
	}
}

// A person accepting a result as it is, when no judge could look, keeps the
// words they read; only a retry makes them stale.
func TestAcceptedSummaryIsNotStale(t *testing.T) {
	task := must(t, Task{},
		ev(EvTaskCreated, Spec{Goal: "g", Brief: "b", Capabilities: []string{"work"}}),
		ev(EvTaskDispatched, Dispatched{Tier: TierOrchestrator, Judge: true}))
	task = answer(t, task, Action{Kind: ActComplete, Summary: "as read", Evidence: raw(`{"from":"general knowledge"}`)})
	task = must(t, task, ev(EvGateChecked, GateChecked{Step: 1}))
	task = must(t, task, ev(EvTaskBlocked, Blocked{Reason: ReasonJudge, Detail: "nobody could look it over"}))
	task = settlePure(t, must(t, task, ev(EvTaskResolved, Resolved{Decision: ResolveAccept, By: "ada"})))
	if task.State != StateDone || task.Result.Summary != "as read" {
		t.Fatalf("got %s %+v", task.State, task.Result)
	}
}
