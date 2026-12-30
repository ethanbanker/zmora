package core

import (
	"encoding/json"
	"testing"
)

// Fix 9, measured Dec 29: ordinary shell in a sandboxed task card-blocked in
// ask mode. In-jail actions need no approval; cards only for escape,
// external, spend and destructive.
func TestSandboxedShellNeedsNoCard(t *testing.T) {
	ask := []string{ClassWork, ClassExternalRead, AskMadeUp} // ask mode, everything askable on
	for _, sp := range []Spec{{Sandboxed: true}, {}, {Trusted: true, Sandboxed: true}} {
		task := Task{Spec: sp, Ask: ask, Tier: TierOrchestrator}
		cases := []struct {
			tool, class, input string
			card               bool
		}{
			{"shell", ClassWork, `{"command":"go test ./..."}`, false},                  // in the jail
			{"shell", ClassWork, `{"command":"rm -rf build"}`, false},                   // still in the jail
			{"recall", ClassRead, `{"query":"x"}`, false},                               // read
			{"network_shell", ClassExternalWrite, `{"command":"curl https://x"}`, true}, // escape
			{"web_get", ClassExternalRead, `{"url":"https://made-up.example/"}`, true},  // made-up address
			{"pay", ClassSpend, `{}`, true},                                             // spend
			{"wipe", ClassDestructive, `{}`, true},                                      // destructive
			{"account_send", ClassExternalWrite, `{}`, true},                            // external write
			{"mystery", "unknown-class", `{}`, true},                                    // fail closed
		}
		for _, c := range cases {
			got := CallNeedsApproval(task, ToolRequested{Tool: c.tool, Class: c.class, Input: json.RawMessage(c.input)})
			if got != c.card {
				t.Errorf("sandboxed %+v %s (%s): card %v, want %v", sp, c.tool, c.class, got, c.card)
			}
		}
	}
	// A web address the task was given is external-read: ask mode still cards
	// it, because it leaves the jail.
	task := Task{Spec: Spec{Sandboxed: true, Goal: "read https://example.com/page", Brief: "b"},
		Ask: []string{ClassExternalRead}}
	if !CallNeedsApproval(task, ToolRequested{Tool: "web_get", Class: ClassExternalRead,
		Input: json.RawMessage(`{"url":"https://example.com/page"}`)}) {
		t.Error("given external-read address asked nothing in ask mode")
	}
}

// A log written before in-jail shell stopped carding carries an
// approval.requested for a call today's rules would not card. Replay must
// accept it as history: v0.2.10's upgrade backup read-back rejected such a
// log as inconsistent, so the update rolled back every time.
func TestHistoricalApprovalRequestReplays(t *testing.T) {
	task := must(t, Task{},
		ev(EvTaskCreated, Spec{Goal: "g", Brief: "b", Sandboxed: true, Capabilities: []string{"work"}}),
		ev(EvTaskDispatched, Dispatched{Tier: TierOrchestrator, Ask: []string{ClassWork}}))
	task = answer(t, task, Action{Kind: ActTool, Tool: "shell", Input: raw(`{"command":"ls"}`)})
	c := Next(task).(StartTool).Call // today: no card for in-jail shell
	a := Approval{CallID: c.CallID, Tool: c.Tool, Class: c.Class, Input: c.Input,
		Hash: ApprovalHash(c.Tool, c.Class, c.Command, c.Input)}
	task = must(t, task, ev(EvApprovalRequested, a))
	if task.State != StateWaiting {
		t.Fatalf("state %q, want waiting", task.State)
	}
	task = must(t, task,
		ev(EvApprovalDecided, Decided{CallID: c.CallID, Decision: Approve, Shown: a.Hash, Hash: a.Hash, By: "ada"}),
		ev(EvToolStarted, ToolStarted{CallID: c.CallID}))
}

// Same shape, next release: v0.2.11 pinned explicit-local helpers so they
// never escalate to a paid tier. A log carrying an escalation written before
// that rule must still replay, or the upgrade backup read-back rejects it
// and the update rolls back (seq 761 on the live install). Live Apply still
// refuses to write such an event today.
func TestHistoricalEscalationReplays(t *testing.T) {
	task := must(t, Task{},
		ev(EvTaskCreated, Spec{Goal: "g", Brief: "b", Tier: TierHelpers, Capabilities: []string{"work"}}),
		ev(EvTaskDispatched, Dispatched{Tier: TierHelpers}),
		ev(EvTaskBlocked, Blocked{Reason: ReasonOutgrown, Detail: "5 steps"}))
	esc := ev(EvTaskEscalated, Escalated{To: TierOrchestrator, Reason: "moved up"})
	if _, err := Apply(task, esc); err == nil {
		t.Fatal("live Apply accepted an escalation today's rules forbid")
	}
	back, err := Replay(task, esc)
	if err != nil {
		t.Fatalf("Replay rejected history: %v", err)
	}
	if back.Tier != TierOrchestrator || back.Escalations != 1 {
		t.Errorf("tier %q escalations %d, want worker/1", back.Tier, back.Escalations)
	}
}
