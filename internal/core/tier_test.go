package core

import (
	"encoding/json"
	"testing"
)

// The tier rename: old names fold to new ones wherever they are named,
// and a stored spec from before the rename reads as it meant then.
func TestNormalizeTier(t *testing.T) {
	for in, want := range map[string]string{
		"worker": TierOrchestrator, "chat": TierOrchestrator, "orchestrator": TierOrchestrator,
		"local": TierHelpers, "swarm": TierHelpers, "helpers": TierHelpers,
		"light": TierSmall, "small": TierSmall,
		"deep": TierDeep, "auto": TierAuto, "title": RoleTitle, "": "", " Local ": TierHelpers,
	} {
		if got := NormalizeTier(in); got != want {
			t.Errorf("NormalizeTier(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMigrateSpec(t *testing.T) {
	// Before the rename, tier "orchestrator" with no lead field was a
	// lead task; it stays one, on the orchestrator chain.
	lead := MigrateSpec(Spec{Tier: "orchestrator"})
	if lead.Tier != TierOrchestrator || !lead.IsLead() {
		t.Errorf("old lead spec = %+v lead %v", lead, lead.IsLead())
	}
	// A worker spec was chat/judgment work with its tools: not a lead.
	chat := MigrateSpec(Spec{Tier: "worker"})
	if chat.Tier != TierOrchestrator || chat.IsLead() {
		t.Errorf("old worker spec = %+v lead %v", chat, chat.IsLead())
	}
	// A new orchestrator spec says lead is false and is read as written.
	fresh := Spec{Tier: TierOrchestrator}
	fresh.SetLead(false)
	if got := MigrateSpec(fresh); got.IsLead() {
		t.Error("new orchestrator spec became a lead")
	}
	for old, want := range map[string]string{"local": TierHelpers, "light": TierSmall, "deep": TierDeep} {
		if got := MigrateSpec(Spec{Tier: old, Failed: old}); got.Tier != want || got.Failed != want {
			t.Errorf("MigrateSpec(%q) = %q/%q, want %q", old, got.Tier, got.Failed, want)
		}
	}
}

// An event log written before the rename replays under the new names:
// created, dispatched, escalated and adjusted tiers all fold, and a
// stored lead keeps its mode (and so its lack of work tools).
func TestReplayOldTierNames(t *testing.T) {
	rawEv := func(typ, payload string) Event {
		return Event{TaskID: "t_1", Profile: "ada", Type: typ, Payload: json.RawMessage(payload)}
	}
	replay := func(evs ...Event) Task {
		t.Helper()
		task := Task{}
		for _, e := range evs {
			var err error
			if task, err = Replay(task, e); err != nil {
				t.Fatalf("replay %s: %v", e.Type, err)
			}
		}
		return task
	}
	created := `{"goal":"g","brief":"b","tier":"local","lifetime":"ephemeral","scope":["."],"output":"read-only","verification":"by eye","capabilities":["read"]}`
	task := replay(rawEv(EvTaskCreated, created),
		rawEv(EvTaskDispatched, `{"tier":"local","reason":"a command can verify it"}`),
		rawEv(EvTaskBlocked, `{"reason":"two_failures","detail":"no"}`),
		rawEv(EvTaskEscalated, `{"from":"local","to":"worker","reason":"failed twice"}`))
	if task.Spec.Tier != TierHelpers || task.Tier != TierOrchestrator {
		t.Errorf("replayed tiers = spec %q run %q, want helpers/orchestrator", task.Spec.Tier, task.Tier)
	}
	lead := replay(rawEv(EvTaskCreated,
		`{"goal":"g","brief":"b","tier":"orchestrator","lifetime":"ephemeral","scope":["."],"output":".","verification":"by eye","capabilities":["read","work"]}`),
		rawEv(EvTaskDispatched, `{"tier":"orchestrator","reason":"asked for explicitly"}`))
	if !lead.Spec.IsLead() || lead.Tier != TierOrchestrator {
		t.Errorf("replayed lead = tier %q lead %v", lead.Tier, lead.Spec.IsLead())
	}
	if ToolProblem(lead, "shell") == "" {
		t.Error("a replayed lead got work tools")
	}
	// A budget fall-through recorded as an escalation to local folds to
	// helpers and keeps the attempt, as it did when written.
	down := replay(rawEv(EvTaskCreated,
		`{"goal":"g","brief":"b","tier":"worker","lifetime":"ephemeral","scope":["."],"output":"read-only","verification":"by eye","capabilities":["read"]}`),
		rawEv(EvTaskDispatched, `{"tier":"worker","reason":"asked for explicitly"}`),
		rawEv(EvTaskBlocked, `{"reason":"budget_exceeded","detail":"spent"}`),
		rawEv(EvTaskEscalated, `{"from":"worker","to":"local","reason":"the budget cannot cover it"}`))
	if down.Tier != TierHelpers || down.State != StateRunning || down.Spec.IsLead() {
		t.Errorf("replayed fall-through = tier %q state %q lead %v", down.Tier, down.State, down.Spec.IsLead())
	}
}
