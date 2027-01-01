package daemon

import (
	"encoding/json"
	"strings"
	"testing"

	"zmora/internal/core"
)

func gcEv(typ string, payload any) core.Event {
	b, _ := json.Marshal(payload)
	return core.Event{Type: typ, TS: "2026-12-30T12:00:00Z", Payload: b}
}

func TestGroupChatRoom(t *testing.T) {
	child := core.Task{ID: "t_child", Profile: "ethan", State: core.StateDone,
		Spec: core.Spec{Goal: "count rows", Tier: core.TierHelpers}}
	p := TaskPage{
		T: core.Task{ID: "t_main", Profile: "ethan", State: core.StateDone,
			Spec: core.Spec{Goal: "do the thing", Tier: core.TierOrchestrator}},
		Children: []Row{{T: child}},
		Events: []core.Event{
			gcEv(core.EvTaskCreated, core.Spec{Goal: "do the thing"}),
			gcEv(core.EvTaskDelegated, core.Delegated{Children: []core.Child{{ID: "t_child", Goal: "count rows"}}}),
			gcEv(core.EvTaskReturned, core.Returned{Results: []core.ChildResult{
				{ID: "t_child", Goal: "count rows", State: core.StateDone, Summary: "42 rows",
					Provider: "steam-engine", Model: "qwen4-caldera (heretic)", Tier: core.TierHelpers}}}),
			gcEv(core.EvTaskCompleted, core.Completed{}),
		},
	}
	v := uiGroupChat(p)
	if len(v.Roster) < 3 {
		t.Fatalf("roster = %d, want person+main+helper", len(v.Roster))
	}
	if v.Roster[0].Icon != "p-person" {
		t.Errorf("person icon = %s", v.Roster[0].Icon)
	}
	var delegate, reply bool
	for _, m := range v.Msgs {
		if m.Kind == "delegate" && m.Mention == "@helper-1" {
			delegate = true
		}
		if m.Kind == "return" && strings.Contains(m.Text, "42 rows") && m.Who.Icon == "p-heretic" {
			reply = true
		}
	}
	if !delegate || !reply {
		t.Errorf("delegate=%v reply=%v msgs=%+v", delegate, reply, v.Msgs)
	}
	if len(v.Threads) != 1 || v.Threads[0].Href != "/tasks/t_child" {
		t.Errorf("threads = %+v", v.Threads)
	}
}

func TestGroupChatIcons(t *testing.T) {
	for _, c := range []struct{ seat, prov, model, tier, want string }{
		{"muse", "", "", "", "p-muse"},
		{"duet", "", "", "", "p-duet"},
		{"other", "", "", "", "p-agent"},
		{"", "steam-engine", "qwen4-caldera (heretic)", core.TierHelpers, "p-heretic"},
		{"", "steam-engine", "qwen3.5-9b-swarm", core.TierSmall, "p-nine"},
		{"", "", "", core.TierOrchestrator, "p-orch"},
		{"", "", "", core.TierSmall, "p-nine"},
	} {
		if got := gcIcon(c.seat, c.prov, c.model, c.tier); got != c.want {
			t.Errorf("gcIcon(%q,%q,%q,%q) = %s, want %s", c.seat, c.prov, c.model, c.tier, got, c.want)
		}
	}
}

func TestChatTurnWorkerRoom(t *testing.T) {
	child := core.Task{ID: "t_child", Profile: "ethan", State: core.StateDone,
		Spec:   core.Spec{Goal: "count rows", Tier: core.TierHelpers},
		Result: &core.Completed{Summary: "42 rows"}}
	u := uiTurnOf(ChatTurn{
		T: core.Task{ID: "t_main", Profile: "ethan", State: core.StateRunning,
			Spec: core.Spec{Goal: "do the thing", Tier: core.TierOrchestrator}},
		Children: []Row{{T: child}}, Viewer: "ethan", Last: true,
	}, false)
	if u.Workers != 1 || u.Worked != 1 || len(u.Room.Threads) != 1 {
		t.Fatalf("workers=%d worked=%d threads=%+v", u.Workers, u.Worked, u.Room.Threads)
	}
}
