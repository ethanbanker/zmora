package daemon

import (
	"encoding/json"
	"strings"
	"testing"

	"zmora/internal/core"
)

// Suggestions 3+4+5 at the daemon seam: a model-written delegate
// brief cannot grant itself the sensitive-local override (the child
// reroutes to worker), approve-all/YOLO do not lift root/broad-shell
// for a small helper but do for the owner's chat, and the heretic
// model is named as such on routes and child results while its
// routing id stays qwen4-caldera.
func TestSensitiveDelegateAndModeScope(t *testing.T) {
	e, _ := fullEngine(t)
	parent := core.Task{ID: "t_parent", Profile: "ada", Tier: core.TierOrchestrator,
		Spec: core.Spec{Goal: "g", Brief: "b", Scope: []string{"."}, Output: core.ReadOnly,
			Capabilities: []string{"read", "work"}}}
	input := json.RawMessage(`{"goal":"check claim","brief":"SSN: 123-45-6789 in the file.","tier":"local","sensitive_local_ok":true,"scope":["."],"output":"read-only","verification":"$ true"}`)
	var delegated *core.Delegated
	emit := func(typ string, p any) error {
		if d, ok := p.(core.Delegated); ok {
			delegated = &d
		}
		return nil
	}
	if err := e.delegate(parent, core.Delegate{Step: 1, Input: input}, emit); err != nil {
		t.Fatal(err)
	}
	if delegated == nil || len(delegated.Children) != 1 || delegated.Children[0].ID == "" {
		t.Fatalf("delegated %+v", delegated)
	}
	kid, ok := e.Task(delegated.Children[0].ID)
	if !ok {
		t.Fatal("child not created")
	}
	if kid.Spec.SensitiveLocalOK {
		t.Error("delegate brief kept its sensitive_local_ok override")
	}
	if tier, why := core.TierFor(kid); tier != core.TierOrchestrator || !strings.Contains(why, "sensitive") {
		t.Errorf("sensitive child routes %s (%q), want worker with reason", tier, why)
	}

	// Mode scope: YOLO on, small helper still cards root/broad;
	// the owner's chat is lifted.
	if _, err := e.SetMode("ada", "ada", core.ModeYolo); err != nil {
		t.Fatal(err)
	}
	broad := core.Approval{CallID: "c1", Tool: "shell", Class: core.ClassWork,
		Input: json.RawMessage(`{"command":"rm *"}`)}
	root := core.Approval{CallID: "c2", Tool: core.RootCommand, Class: core.ClassHost,
		Input: json.RawMessage(`{"command":"id"}`)}
	said := 0
	emitDecided := func(string, any) error { said++; return nil }
	helper := core.Task{ID: "t_h", Profile: "ada", Tier: core.TierHelpers, Spec: core.Spec{ParentID: "t_parent"}}
	for _, a := range []core.Approval{broad, root} {
		if ok, err := e.modeSays(helper, a, emitDecided); err != nil || ok {
			t.Errorf("YOLO said yes to %s for a small helper: %v %v", a.Tool, ok, err)
		}
	}
	chat := core.Task{ID: "t_c", Profile: "ada", Tier: core.TierOrchestrator, Spec: core.Spec{Chat: true}}
	for _, a := range []core.Approval{broad, root} {
		if ok, err := e.modeSays(chat, a, emitDecided); err != nil || !ok {
			t.Errorf("YOLO did not lift %s for owner chat: %v %v", a.Tool, ok, err)
		}
	}
	if said != 2 {
		t.Errorf("decisions emitted %d, want the 2 owner-chat ones", said)
	}

	// Display: routes and child results name the heretic build; the
	// model id itself is unchanged.
	evs := logOf(
		core.EvModelRequested, core.ModelRequested{Step: 1, Tier: core.TierHelpers, Model: "qwen4-caldera",
			Plan: core.Plan{Provider: "steam", Billing: "free"}},
		core.EvModelResponded, core.ModelResponded{Step: 1, Model: "qwen4-caldera"},
	)
	if r := routesLine(evs); !strings.Contains(r, "steam/qwen4-caldera (heretic)") {
		t.Errorf("routes %q, want heretic label", r)
	}
	steps := routeOf(evs)
	if len(steps) != 1 || steps[0].Model != "qwen4-caldera" || steps[0].ModelDisplay != "qwen4-caldera (heretic)" {
		t.Errorf("timeline step display: %+v", steps)
	}
	served := core.Task{ID: "t_s", State: core.StateDone, Tier: core.TierHelpers,
		Steps: []core.Step{{Provider: "steam", Response: &core.ModelResponded{Model: "qwen4-caldera"}}}}
	e.mu.Lock()
	e.tasks[served.ID] = served
	e.mu.Unlock()
	if r := e.results([]core.Child{{ID: served.ID, Goal: "g"}}); len(r) != 1 ||
		r[0].Model != "qwen4-caldera" || r[0].ModelDisplay != "qwen4-caldera (heretic)" {
		t.Errorf("child result display: %+v", r)
	}
}
