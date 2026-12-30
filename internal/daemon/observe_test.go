package daemon

import (
	"encoding/json"
	"strings"
	"testing"

	"zmora/internal/core"
)

func TestFullAccessSeesEveryTask(t *testing.T) {
	full := APIKey{ID: "a", Person: "ethan", Name: "muse", Agent: &Rights{Full: true}}
	plain := APIKey{ID: "b", Person: "ethan", Name: "other", Agent: &Rights{Files: true}}
	ethans := core.Task{ID: "t1", Profile: "ethan"}
	if !full.mine(ethans) {
		t.Fatal("full access cannot see its person's task")
	}
	if plain.mine(ethans) {
		t.Fatal("a plain agent sees a task it did not start")
	}
	if g := full.Agent.all(); !g.Files || !g.Web || !g.Memory || !g.Whole || !g.Logs || !g.Settings {
		t.Fatalf("full does not imply everything: %+v", g)
	}
	if full.own() != "" {
		t.Fatal("full access is not in the whole folder")
	}
}

func TestTimelineShowsTheRoute(t *testing.T) {
	evs := logOf(
		core.EvTaskDispatched, core.Dispatched{Tier: core.TierLocal, Reason: "mechanical"},
		core.EvModelRequested, core.ModelRequested{Step: 1, Tier: core.TierLocal, Model: "qwen4-caldera",
			Plan: core.Plan{Provider: "steam", Billing: "free", FallbackFrom: "claude", FallbackWhy: "limit"}},
		core.EvModelResponded, core.ModelResponded{Step: 1, Model: "qwen4-caldera",
			Action: core.Action{Kind: core.ActTool, Tool: "shell"}, Usage: core.Usage{TokensIn: 10, TokensOut: 5}},
		core.EvToolRequested, core.ToolRequested{CallID: "c", Tool: "shell", Class: "work"},
		core.EvApprovalDecided, core.Decided{CallID: "c", Decision: core.Approve, By: "ethan"},
		core.EvTaskCompleted, core.Completed{Summary: "done", Evidence: json.RawMessage(`{"command":"go test ./..."}`)},
	)
	steps := routeOf(evs)
	var kinds []string
	for _, s := range steps {
		kinds = append(kinds, s.Kind)
	}
	if got := strings.Join(kinds, ","); got != "dispatched,model,tool,approval,completed" {
		t.Fatalf("kinds %s", got)
	}
	m := steps[1]
	if m.Provider != "steam" || m.Model != "qwen4-caldera" || m.Tier != core.TierLocal || m.Billing != "free" ||
		!strings.Contains(m.Fallback, "claude") {
		t.Fatalf("model step %+v", m)
	}
	if steps[3].Approval != "approved by ethan" || !strings.Contains(steps[4].Evidence, "go test") {
		t.Fatalf("approval/evidence %+v %+v", steps[3], steps[4])
	}
	if r := routesLine(evs); !strings.Contains(r, "steam/qwen4-caldera") {
		t.Fatalf("routes %q", r)
	}
	// The page timeline shows the route without unfolding Advanced.
	seen := folded(uiHTML(t, TaskPage{T: core.Task{ID: "t1", State: core.StateDone,
		Spec: core.Spec{Goal: "x"}}, Events: evs}))
	if !strings.Contains(seen, "steam/qwen4-caldera") {
		t.Fatal("route not visible on the task page")
	}
}

// A failed model step shows its usage, marked estimated when the provider
// reported none: unknown, not zero.
func TestTimelineShowsEstimatedUsageOnFailure(t *testing.T) {
	evs := logOf(
		core.EvModelRequested, core.ModelRequested{Step: 1, Tier: core.TierWorker, Model: "sonnet",
			Plan: core.Plan{Provider: "claude", Billing: "subscription"}},
		core.EvModelFailed, core.ModelFailed{Step: 1, Error: "claude: no result (exit 1)",
			Usage: core.Usage{TokensIn: 4200, Estimated: true}},
	)
	steps := routeOf(evs)
	if len(steps) != 1 || steps[0].TokensIn != 4200 || !steps[0].UsageEstimated {
		t.Fatalf("steps %+v", steps)
	}
	b, _ := json.Marshal(steps[0])
	if !strings.Contains(string(b), `"usage_estimated":true`) {
		t.Fatalf("timeline JSON %s", b)
	}
}
