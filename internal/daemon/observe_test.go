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
		core.EvTaskDispatched, core.Dispatched{Tier: core.TierHelpers, Reason: "mechanical"},
		core.EvModelRequested, core.ModelRequested{Step: 1, Tier: core.TierHelpers, Model: "qwen4-caldera",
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
	if m.Provider != "steam" || m.Model != "qwen4-caldera" || m.Tier != core.TierHelpers || m.Billing != "free" ||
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
		core.EvModelRequested, core.ModelRequested{Step: 1, Tier: core.TierOrchestrator, Model: "sonnet",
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

// The harness's own small work around a task — naming it, sizing it — is on
// the timeline with the model that did it, so "are titles on the side model"
// is answerable from the record.
func TestTimelineShowsSideWork(t *testing.T) {
	evs := logOf(
		core.EvAsideRequested, core.AsideRequested{Key: core.AsideTitle, ModelRequested: core.ModelRequested{
			Tier: core.RoleTitle, Model: "side", Plan: core.Plan{Provider: "side-box", Billing: "free"}}},
		core.EvAsideAnswered, core.AsideAnswered{Key: core.AsideTitle, Role: core.RoleTitle, Model: "side",
			Used: "Count the lines", Usage: core.Usage{TokensIn: 224, TokensOut: 40}},
		core.EvAsideRequested, core.AsideRequested{Key: core.AsideSize, ModelRequested: core.ModelRequested{
			Tier: core.RoleSize, Model: "small", Plan: core.Plan{Provider: "steam", Billing: "free"}}},
		core.EvAsideAnswered, core.AsideAnswered{Key: core.AsideSize, Role: core.RoleSize, Model: "small",
			Used: "small", Usage: core.Usage{TokensIn: 285, TokensOut: 19}},
	)
	steps := routeOf(evs)
	if len(steps) != 2 || steps[0].Kind != "aside" || steps[0].Tier != core.RoleTitle ||
		steps[0].Provider != "side-box" || steps[0].Model != "side" || steps[0].Title != "Count the lines" ||
		steps[0].TokensIn != 224 || steps[1].Tier != core.RoleSize || steps[1].Model != "small" {
		t.Fatalf("steps %+v", steps)
	}
	if r := routesLine(evs); !strings.Contains(r, "title: side-box/side") || !strings.Contains(r, "size: steam/small") {
		t.Fatalf("routes %q", r)
	}
}
