package daemon

import (
	"context"
	"os"
	"strings"
	"testing"
)

// A chat turn is the orchestrator (lead, no work tools) unless the person
// pinned something explicit: a locked model talks itself.
func TestChatTurnIsLeadByDefault(t *testing.T) {
	e, _, _ := slashEngine(t)
	defer e.Close()
	ctx := context.Background()

	root, err := e.Say(ctx, "ada", "", "", "show me images of dogs", allMay)
	if err != nil {
		t.Fatal(err)
	}
	task, ok := e.Task(root)
	if !ok || !task.Spec.IsLead() {
		t.Fatalf("chat turn lead = %v, want lead orchestrator", task.Spec.IsLead())
	}
	if task.Spec.OwnCopy {
		t.Error("a lead writes nothing itself; OwnCopy must be off")
	}

	if _, err := e.Slash(ctx, "ada", "", "/model box/small"); err != nil {
		t.Fatal(err)
	}
	root, err = e.Say(ctx, "ada", "", "", "hello there", allMay)
	if err != nil {
		t.Fatal(err)
	}
	task, _ = e.Task(root)
	if task.Spec.IsLead() {
		t.Error("a locked-model chat talks to that model itself; not lead")
	}
}

// Worker room header (Ethan screenshot, Jan 1 2027): at 8 workers the
// avatar stack squeezed and covered the "8 workers / working" text. The
// stack is capped and never shrinks; the text has its own flex column.
func TestRoomBarStackCannotCoverText(t *testing.T) {
	b, err := os.ReadFile("web/ui/ui.css")
	if err != nil {
		t.Fatal(err)
	}
	css := string(b)
	for _, want := range []string{
		".room-stack{display:flex;flex:0 0 auto;align-items:center;min-width:26px}",
		".room-stack .px{width:26px;height:26px;min-width:26px;aspect-ratio:1;flex:0 0 26px;",
		".room-stack .px:nth-child(-n+4){margin-right:-7px}",
		".room-stack .px:nth-child(n+6){display:none}",
		".room-in{flex:1 1 auto;min-width:0}",
		".room-chev{flex:none;",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("ui.css missing %q", want)
		}
	}
	h, err := os.ReadFile("web/ui/chat.html")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(h), `<span class="room-in"><b>`) {
		t.Error("chat.html room header text needs the room-in column")
	}
	if !strings.Contains(string(h), `{{if eq $u.Workers 1}}worker{{else}}workers{{end}}`) {
		t.Error("chat.html room header needs singular worker grammar")
	}
}
