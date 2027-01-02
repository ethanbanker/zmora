package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"zmora/internal/core"
	"zmora/internal/model"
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

// Regression, Dec 30 2026: Ethan typed "@Duet hello, ping me on my phone"
// and got "Brief refused: notes: an agent from outside cannot use
// anybody's notes" — a chat turn carries the person's notes by default,
// and the seat branch intersected capabilities but never notes, so equip
// refused the whole brief for an optional capability. Unavailable
// capabilities drop visibly; the task goes on.
func TestMentionSeatDropsNotesInsteadOfRefusing(t *testing.T) {
	e, d, r := slashEngine(t)
	defer e.Close()
	seatFixture(e)
	notes := filepath.Join(d, "notes")
	if err := os.MkdirAll(notes, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := r.Update(func(c *model.Config) error {
		for i := range c.People {
			if c.People[i].Name == "ada" {
				c.People[i].Notes = &model.Notes{Folder: notes}
			}
		}
		return nil
	}, nil); err != nil {
		t.Fatal(err)
	}
	id, err := e.Say(context.Background(), "ada", "", "", "@duet hello, ping me on my phone when you receive this", May{})
	if err != nil {
		t.Fatalf("@duet hello refused: %v", err)
	}
	task, ok := e.Task(id)
	if !ok || task.Spec.Agent == nil || task.Spec.Agent.Name != "duet" {
		t.Fatalf("mention did not stamp the seat: %+v", task.Spec.Agent)
	}
	if len(task.Spec.Notes) != 0 || len(task.Spec.NotesWrite) != 0 {
		t.Fatalf("seat kept notes it may not use: %v %v", task.Spec.Notes, task.Spec.NotesWrite)
	}
	if !strings.Contains(strings.Join(task.Spec.Dropped, ";"), "notes") ||
		!strings.Contains(task.Spec.Brief, "dropped because @duet") {
		t.Fatalf("drop not visible: dropped=%v brief=%q", task.Spec.Dropped, task.Spec.Brief)
	}
	// A delegate brief naming notes and a send capability the seat lacks
	// is likewise bounded, not refused.
	parent := core.Task{ID: "t_parent2", Profile: "ada", Tier: core.TierOrchestrator,
		Spec: core.Spec{Goal: "fan out", Capabilities: []string{"read", "work", core.ClassExternalWrite},
			Scope: []string{"."}, Notes: []string{"."}, Budget: core.Budget{MaxCostUSD: 10}}}
	raw, _ := json.Marshal(map[string]any{"tasks": []any{
		map[string]any{"goal": "hello", "brief": "Context: the person asked for a hello through this seat. Task: say hello in 1 line. Inputs: no name was given. Tools: no tool is needed. Constraints: one short line only, do not send anything elsewhere. Done when: exactly one greeting line exists. Return: that line as the summary, as evidence. Blocked if: the seat cannot answer — say so instead of guessing.", "tier": "small", "scope": []string{"."},
			"output": "read-only", "verification": "by eye", "notes": []string{"."},
			"capabilities": []string{"read", core.ClassExternalWrite}, "agent_name": "duet"},
	}})
	var got any
	emit := func(kind string, payload any) error { got = payload; return nil }
	if err := e.delegate(parent, core.Delegate{Step: 1, Input: raw}, emit); err != nil {
		t.Fatal(err)
	}
	dl, ok := got.(core.Delegated)
	if !ok || len(dl.Children) != 1 || dl.Children[0].ID == "" {
		t.Fatalf("delegate to duet refused: %+v", got)
	}
	child, _ := e.Task(dl.Children[0].ID)
	if len(child.Spec.Notes) != 0 || has(child.Spec.Capabilities, core.ClassExternalWrite) {
		t.Fatalf("child kept what the seat lacks: notes=%v caps=%v", child.Spec.Notes, child.Spec.Capabilities)
	}
	if len(child.Spec.Dropped) < 2 {
		t.Fatalf("child drops not recorded: %v", child.Spec.Dropped)
	}
}

// The ping half of that message: an agent task can notify its own person
// at once; with no notice place set up it says so plainly instead of
// failing, and three pings a task is the limit.
func TestNotifyPersonTool(t *testing.T) {
	e, _, _ := slashEngine(t)
	defer e.Close()
	task := core.Task{ID: "t_ping", Profile: "ada",
		Spec: core.Spec{Goal: "ping", Agent: &core.ByAgent{Name: "duet"}}}
	out, err := e.notifyPersonTool(context.Background(), task, "hello")
	if err != nil || !strings.Contains(out, "went nowhere") {
		t.Fatalf("no-device ping: %q %v", out, err)
	}
	if _, err := e.notifyPersonTool(context.Background(), task, "  "); err == nil {
		t.Fatal("empty ping must refuse")
	}
	for i := 0; i < 3; i++ {
		task.Steps = append(task.Steps, core.Step{Call: &core.Call{Tool: "notify_person",
			Result: &core.ToolFinished{State: "done"}}})
	}
	if _, err := e.notifyPersonTool(context.Background(), task, "again"); err == nil ||
		!strings.Contains(err.Error(), "three times") {
		t.Fatalf("ping limit: %v", err)
	}
}
