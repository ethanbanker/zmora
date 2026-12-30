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
		task := Task{Spec: sp, Ask: ask, Tier: TierWorker}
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
