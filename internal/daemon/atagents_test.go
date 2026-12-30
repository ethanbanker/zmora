package daemon

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"zmora/internal/core"
)

func seatFixture(e *Engine) {
	e.agentsAll = func() []APIKey {
		return []APIKey{
			{ID: "aaaa1111", Person: "ada", Name: "muse", Agent: &Rights{Files: true, Web: true, TaskUSD: 2, DayUSD: 5}},
			{ID: "bbbb2222", Person: "ada", Name: "duet", Agent: &Rights{TaskUSD: 1, DayUSD: 2}},
			{ID: "cccc3333", Person: "ben", Name: "bens", Agent: &Rights{Full: true, TaskUSD: 9, DayUSD: 9}},
		}
	}
}

func TestMentionDelegatesToSeat(t *testing.T) {
	e, _, _ := slashEngine(t)
	defer e.Close()
	seatFixture(e)
	id, err := e.Say(context.Background(), "ada", "", "", "@muse count the files", May{Files: true})
	if err != nil {
		t.Fatal(err)
	}
	task, ok := e.Task(id)
	if !ok || task.Spec.Agent == nil || task.Spec.Agent.Name != "muse" || task.Spec.Agent.From != "ada" {
		t.Fatalf("mention did not stamp the seat: %+v", task.Spec.Agent)
	}
	if task.Spec.Budget.MaxCostUSD > 2 {
		t.Fatalf("seat per-task budget not applied: %v", task.Spec.Budget.MaxCostUSD)
	}
	if !strings.Contains(task.Spec.Brief, "count the files") {
		t.Fatalf("brief lost the ask: %q", task.Spec.Brief)
	}
	// Unknown seat and somebody else's seat both refuse plainly.
	if _, err := e.Say(context.Background(), "ada", "", "", "@nope do it", May{}); err == nil || !strings.Contains(err.Error(), "@muse") {
		t.Fatalf("unknown seat: %v", err)
	}
	if _, err := e.Say(context.Background(), "ada", "", "", "@bens do it", May{}); err == nil {
		t.Fatal("another person's seat must not be mentionable")
	}
	// A read-only seat's turn is read-only whatever the toggles said.
	id, err = e.Say(context.Background(), "ada", "", "", "@duet look at this", May{Files: true, Send: true})
	if err != nil {
		t.Fatal(err)
	}
	task, _ = e.Task(id)
	if task.Spec.Output != core.ReadOnly || has(task.Spec.Capabilities, core.ClassExternalWrite) {
		t.Fatalf("plain seat widened: output=%q caps=%v", task.Spec.Output, task.Spec.Capabilities)
	}
}

func TestDelegateFanOutToSeat(t *testing.T) {
	e, _, _ := slashEngine(t)
	defer e.Close()
	seatFixture(e)
	parent := core.Task{ID: "t_parent", Profile: "ada", Tier: core.TierOrchestrator,
		Spec: core.Spec{Goal: "fan out", Capabilities: []string{"read", "work", "web-read"}, Scope: []string{"."}, Budget: core.Budget{MaxCostUSD: 10}}}
	brief := func(goal string) map[string]any {
		return map[string]any{"goal": goal, "brief": "do " + goal, "tier": "local", "scope": []string{"."},
			"output": "read-only", "verification": "by eye", "capabilities": []string{"read"}, "agent_name": "muse"}
	}
	raw, _ := json.Marshal(map[string]any{"tasks": []any{brief("one"), brief("two"), brief("three")}})
	var got any
	emit := func(kind string, payload any) error { got = payload; return nil }
	if err := e.delegate(parent, core.Delegate{Step: 1, Input: raw}, emit); err != nil {
		t.Fatal(err)
	}
	d, ok := got.(core.Delegated)
	if !ok || len(d.Children) != 3 {
		t.Fatalf("fan-out children: %+v", got)
	}
	for _, c := range d.Children {
		child, ok := e.Task(c.ID)
		if !ok || child.Spec.Agent == nil || child.Spec.Agent.Name != "muse" || child.Spec.Agent.From != "t_parent" {
			t.Fatalf("child not under seat: %+v", child.Spec.Agent)
		}
		if child.Spec.Budget.MaxCostUSD > 2 {
			t.Fatalf("child over seat budget: %v", child.Spec.Budget.MaxCostUSD)
		}
		if child.Spec.Trusted {
			t.Fatal("plain seat child must stay jailed")
		}
	}
	// Unknown seat refuses that brief, others still run.
	raw, _ = json.Marshal(map[string]any{"tasks": []any{
		map[string]any{"goal": "x", "brief": "x", "tier": "local", "scope": []string{"."}, "output": "read-only", "verification": "by eye", "agent_name": "ghost"},
		brief("ok"),
	}})
	if err := e.delegate(parent, core.Delegate{Step: 2, Input: raw}, emit); err != nil {
		t.Fatal(err)
	}
	d = got.(core.Delegated)
	if len(d.Children) != 2 || d.Children[0].ID != "" || d.Children[1].ID == "" {
		t.Fatalf("unknown seat handling: %+v", d.Children)
	}
}

func TestAgentsMenuAndBook(t *testing.T) {
	e, _, _ := slashEngine(t)
	defer e.Close()
	seatFixture(e)
	agents := e.AgentsFor("ada")
	if len(agents) != 2 {
		t.Fatalf("ada seats: %+v", agents)
	}
	book := string(SlashBookJSON(e.SlashCommandsFor("ada"), nil, agents))
	if !strings.Contains(book, `"muse"`) || !strings.Contains(book, "/agents") {
		t.Fatalf("book misses agents: %s", book)
	}
	if name, rest, ok := mentionOf("@muse do it"); !ok || name != "muse" || rest != "do it" {
		t.Fatalf("mentionOf: %q %q %v", name, rest, ok)
	}
	if _, _, ok := mentionOf("mail me@example.com"); ok {
		t.Fatal("mid-text @ is not a mention")
	}
}
