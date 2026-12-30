package daemon

import (
	"net/url"

	"testing"
	"zmora/internal/core"

	"zmora/internal/model"
)

// Swipe hide/archive: per person, event-logged, home lists split, search
// keeps archived (labelled) and drops hidden, restore brings it back.
func TestChatHideArchive(t *testing.T) {
	e, _ := platformEngine(t)
	defer e.Close()
	s := platformWeb(e)
	ada := scope{me: model.Person{Name: "ada", Owner: true}}

	// Somebody else's chat cannot be moved, and nonsense states refuse.
	if err := e.SetChatVisibility("ben", "c_ada", ChatHidden); err == nil {
		t.Fatal("ben hid ada's chat")
	}
	if err := e.SetChatVisibility("ada", "c_ada", "gone"); err == nil {
		t.Fatal("nonsense state accepted")
	}

	// Archive through the endpoint the swipe/menu posts to.
	body, ct := formBody(url.Values{"state": {ChatArchived}})
	if code, out := asPerson(s, "ada", "POST", "/c/c_ada/visibility", body, ct); code != 303 {
		t.Fatalf("archive post: %d %s", code, out)
	}
	if got := e.ChatVisibility("ada", "c_ada"); got != ChatArchived {
		t.Fatalf("visibility = %q", got)
	}
	if got := e.ChatVisibility("ben", "c_ada"); got != "" {
		t.Fatalf("ada's archive leaked to ben: %q", got)
	}

	// Home lists: off Recent, in Archived; page carries swipe actions.
	lists := func() (recent, archived, hidden []ChatItem) {
		all := e.Tasks()
		by := map[string]core.Task{}
		for _, tk := range all {
			by[tk.ID] = tk
		}
		recent, _, archived, hidden = s.chats("ada", all, by)
		return
	}
	recent, archived, _ := lists()
	for _, c := range recent {
		if c.ID == "c_ada" {
			t.Fatal("archived chat still on home list")
		}
	}
	if len(archived) != 1 || archived[0].ID != "c_ada" {
		t.Fatalf("archived list = %+v", archived)
	}
	home := uiHTML(t, ChatPage{Shell: Shell{SetUp: true, Viewer: Viewer{Name: "ada", Owner: true}},
		May: allMay, Recent: recent, Archived: archived})
	uiHas(t, home, "Archived chats (1)", `data-vis="hidden"`, `data-vis="archived"`, "Restore")

	// Archived stays searchable, labelled.
	found := false
	for _, h := range e.globalSearch(ada, "quokka chat of ada", 50) {
		if h.Path == "/c/c_ada" {
			found = true
			if !h.Archived {
				t.Error("archived hit not labelled")
			}
		}
	}
	if !found {
		t.Fatal("archived chat not in search")
	}

	// Hide: out of search too. Restore: back everywhere.
	if err := e.SetChatVisibility("ada", "c_ada", ChatHidden); err != nil {
		t.Fatal(err)
	}
	for _, h := range e.globalSearch(ada, "quokka chat of ada", 50) {
		if h.Path == "/c/c_ada" {
			t.Fatal("hidden chat in search")
		}
	}
	_, archived, hidden := lists()
	if len(hidden) != 1 || len(archived) != 0 {
		t.Fatalf("hidden/archived = %v/%v", hidden, archived)
	}
	if err := e.SetChatVisibility("ada", "c_ada", ChatShown); err != nil {
		t.Fatal(err)
	}
	recent, _, _ = lists()
	back := false
	for _, c := range recent {
		back = back || c.ID == "c_ada"
	}
	if !back {
		t.Fatal("restored chat not back on home")
	}
}
