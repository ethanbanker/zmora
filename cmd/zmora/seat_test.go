package main

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"
	"time"

	"zmora/internal/core"
	"zmora/internal/daemon"
)

func (a *program) settles(id string) daemon.APITask {
	x := a.waits(id)
	for i := 0; i < 5 && (x.Status == "working" || x.Status == "queued"); i++ {
		x = a.waits(id)
	}
	return x
}

// An agent's file work in its folder: asked for when the person's rules ask before
// changing files, and then the note says what it wants to do. With approve all, it runs
// to the end with nobody there; sending still waits. YOLO lets that through too, and
// every page says it is on. Each yes says which gave it.
func TestASeatsFileWorkNeedsNobodyWithApproveAll(t *testing.T) {
	r, ada, _ := twoPeople(t)
	rules := url.Values{"for": {"ada"}, "depth": {"2"}, "children": {"4"}, "tokens": {"9000"}, "minutes": {"7"}, "usd": {"0.25"}, "helper_wait": {"3"}, "board_wait": {"12"}, "skills_dir": {""}, "ask_work": {"1"}}
	if code, page := ada.post("/rules", rules); code != 200 {
		t.Fatal(code, words(page))
	}
	muse := ada.agent("Muse", "files", "1")
	work := func() daemon.APITask {
		return muse.settles(muse.asks(ask(use("shell", map[string]string{"command": "mkdir -p notes && echo hi > notes/a.txt"}), finish())).ID)
	}

	x := work()
	if x.Status != "needs_person" || !strings.Contains(x.Note, "mkdir -p notes") || !strings.Contains(x.Note, core.ClassWork) {
		t.Fatalf("what needs a yes is not said: %+v", x)
	}
	if p := words(ada.get("/tasks/" + x.ID)); !strings.Contains(p, "mkdir -p notes") {
		t.Errorf("the card does not show the command: %s", p)
	}

	// Approve all, from a chat.
	if p := words(ada.must("/say", "text", "/approve all")); !strings.Contains(p, "Approve all is on") {
		t.Fatalf("%s", p)
	}
	// The question it asked before goes on by itself, as Muse's did not.
	if x = muse.settles(x.ID); x.Status != "done" {
		t.Fatalf("the question asked before approve all was turned on still waits: %+v", x)
	}
	if d := lastDecided(r, x.ID); d.Mode != core.ModeApproveAll {
		t.Errorf("%+v", d)
	}
	if x = work(); x.Status != "done" {
		t.Fatalf("approve all did not say yes to file work: %+v", x)
	}
	if d := lastDecided(r, x.ID); d.Mode != core.ModeApproveAll || d.By != "ada" || d.Grant != "" {
		t.Errorf("the yes does not say approve all gave it: %+v", d)
	}
	if p := words(ada.get("/")); !strings.Contains(p, "Approve all is on") {
		t.Errorf("no page says approve all is on: %s", p)
	}

	// Sending still waits.
	send := ada.agent("Post", "files", "1", "send", "1")
	var y daemon.APITask
	send.must(201, "POST", "/api/v1/tasks", asks(message{"anna@example.com", "hi"}), &y)
	if y = send.settles(y.ID); y.Status != "needs_person" || !strings.Contains(y.Note, "send_message") || !strings.Contains(y.Note, "asked every time") {
		t.Fatalf("approve all let a message out, or does not say why it waits: %+v", y)
	}

	// YOLO: owners only, a fresh yes, and a bar on every page.
	if p := words(ada.must("/say", "text", "/yolo on")); !strings.Contains(p, "YOLO is on") {
		t.Fatalf("%s", p)
	}
	if p := words(ada.get("/rules")); !strings.Contains(p, "YOLO is on.") {
		t.Errorf("no bar: %s", p)
	}
	var z daemon.APITask
	send.must(201, "POST", "/api/v1/tasks", asks(message{"anna@example.com", "hi"}), &z)
	if z = send.settles(z.ID); z.Status != "done" {
		t.Fatalf("YOLO did not let it through: %+v", z)
	}
	if d := lastDecided(r, z.ID); d.Mode != core.ModeYolo {
		t.Errorf("%+v", d)
	}

	// Off again: it asks. And the log has each change.
	ada.must("/say", "text", "/approve ask")
	if x = work(); x.Status != "needs_person" {
		t.Fatalf("still says yes after it was turned off: %+v", x)
	}
	if p := words(ada.get("/")); strings.Contains(p, "is on.") {
		t.Errorf("the bar stayed: %s", p)
	}
	n := 0
	for _, ev := range r.events(core.EvSettings) {
		if strings.Contains(string(ev.Payload), `"mode":{`) {
			n++
		}
	}
	if n != 3 {
		t.Errorf("%d mode changes in the log", n)
	}
}

// Ben is not an owner: approve all is his to set, YOLO is not.
func TestOnlyAnOwnerTurnsOnYolo(t *testing.T) {
	_, _, ben := twoPeople(t)
	if p := words(ben.must("/say", "text", "/approve all")); !strings.Contains(p, "Approve all is on") {
		t.Fatalf("%s", p)
	}
	code, p := ben.post("/say", url.Values{"text": {"/yolo"}})
	if code != 409 || !strings.Contains(words(p), "Only an owner can turn on YOLO") {
		t.Fatalf("%d %s", code, words(p))
	}
	if p := words(ben.must("/say", "text", "/model")); !strings.Contains(p, "No model is set up for you yet") {
		t.Errorf("/model: %s", p)
	}
	if p := words(ben.must("/say", "text", "/help")); !strings.Contains(p, "/yolo on") {
		t.Errorf("/help: %s", p)
	}
}

func lastDecided(r *rig, task string) (d core.Decided) {
	for _, ev := range r.events(core.EvApprovalDecided) {
		if ev.TaskID == task {
			json.Unmarshal(ev.Payload, &d)
		}
	}
	return d
}

// On an open site YOLO needs the passkey again, and afterwards the page is the one
// where it is turned on, not the account page.
func TestYoloTakesThePasskeyAgainAndComesBack(t *testing.T) {
	_, _, ada, key, _ := openSite(t)
	ada.aged(16 * time.Minute)
	for _, try := range []struct{ path, k, v string }{{"/say", "text", "/yolo on"}, {"/mode", "mode", "yolo"}} {
		_, page := ada.post(try.path, url.Values{try.k: {try.v}})
		if !strings.Contains(page, "Is it you?") || !strings.Contains(page, "/rules#mode") {
			t.Fatalf("%s: %s", try.path, words(page))
		}
	}
	if p := words(ada.get("/")); strings.Contains(p, "YOLO is on") {
		t.Fatal("YOLO went on without the passkey")
	}
	if n, x := ada.taps(key); n != 200 {
		t.Fatal(n, x)
	}
	if p := words(ada.must("/say", "text", "/yolo on")); !strings.Contains(p, "YOLO is on") {
		t.Fatalf("%s", p)
	}
}
