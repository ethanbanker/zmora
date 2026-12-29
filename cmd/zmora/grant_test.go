package main

import (
	"encoding/json"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"zmora/internal/core"
	"zmora/internal/daemon"
	"zmora/internal/fake"
)

// Always allow: a person says yes once on the card and the same kind of call goes on
// without asking, in their own tasks, until they take it back; every use is in the log.
// What sends out, deletes or spends has no such button and refuses one that is forged.

func newGrantRig(t *testing.T) *rig {
	r := newRig(t)
	kill9(r.hand)
	d := r.dir()
	os.WriteFile(d+"/tool", []byte("#!/bin/sh\nmkdir -p "+d+"/sent\ncat > "+d+"/sent/$1.$ZMORA_CALL_ID\necho sent\n"), 0o755)
	tool := func(name, class string) core.Tool {
		return core.Tool{Name: name, Class: class, Description: "x", Command: []string{d + "/tool", name},
			Input: json.RawMessage(`{"type":"object","properties":{"to":{"type":"string"},"body":{"type":"string"}},"required":["to","body"]}`)}
	}
	b, _ := json.Marshal([]core.Tool{tool("look_up", core.ClassExternalRead), tool("send_message", core.ClassExternalWrite),
		tool("wipe_disk", core.ClassDestructive), tool("buy_thing", core.ClassSpend)})
	os.WriteFile(d+"/tools.json", b, 0o644)
	r.handArgs = []string{"--tools", d + "/tools.json"}
	r.daemonArgs = []string{"--web", webAddr}
	r.startHand()
	r.startDaemon()
	r.waitUp()
	return r
}

func grantTask(turns ...fake.Turn) core.Spec {
	sp := brief(fake.Script{Turns: append(turns, finish())})
	sp.Capabilities = []string{core.ClassRead, core.ClassExternalRead, core.ClassExternalWrite}
	return sp
}

var alwaysRE = regexp.MustCompile(`<button class="btn always-btn"[^>]*value="approve-always"[^>]*>([^<]*)</button>`)

func TestAlwaysAllowIsScopedRevocableAndLogged(t *testing.T) {
	r := newGrantRig(t)
	p := r.signIn()
	// Pages from the web are asked for, so that there is something to always allow.
	if code, page := p.post("/rules", url.Values{"depth": {"3"}, "children": {"5"}, "tokens": {"9000"}, "minutes": {"7"}, "usd": {"0.25"},
		"helper_wait": {"3"}, "board_wait": {"48"}, "ask_web": {"1"}, "skills_dir": {""}}); code != 200 {
		t.Fatal(code, words(page))
	}
	look := message{"a.example", "what is new"}
	id := r.must(grantTask(use("look_up", look), use("look_up", look), use("send_message", tricky), use("send_message", tricky)))

	// The first look_up asks, and its card offers to always allow it.
	r.waiting(id)
	m := alwaysRE.FindStringSubmatch(p.get("/tasks/" + id))
	if m == nil || !strings.Contains(m[1], "Always allow") {
		t.Fatal("no always-allow button on the card")
	}
	if code, page := p.press(id, "approve-always", nil); code != 200 {
		t.Fatal(code, words(page))
	}
	// The second goes on without anybody, and the log says which always-allow let it.
	a := r.waiting(id) // now send_message
	if a.Tool != "send_message" || len(r.sent("look_up")) != 2 {
		t.Fatalf("waits for %s; look_up ran %d times", a.Tool, len(r.sent("look_up")))
	}
	// Sending out: no button, it says why, and a forged always-allow is refused with
	// nothing run and nothing kept.
	page := p.get("/tasks/" + id)
	if alwaysRE.MatchString(page) || !strings.Contains(page, "asked every time") {
		t.Fatal("sending out offers an always-allow")
	}
	if code, _ := p.press(id, "approve-always", nil); code == 200 || len(r.sent("send_message")) != 0 {
		t.Fatal("a forged always-allow for sending out was taken", code)
	}
	for i := 0; i < 2; i++ {
		a := r.waiting(id)
		if err := call(r.data, "POST", "/tasks/"+id+"/decide", daemon.Decision{CallID: a.CallID, Decision: core.Approve, Shown: a.Hash, By: "ada", Always: true}, nil); err == nil {
			t.Fatal("the API kept an always-allow for sending out")
		}
		p.press(id, "approve", nil)
		r.until(5*time.Second, "sent", func() bool { return len(r.sent("send_message")) == i+1 })
	}
	if x := r.settled(id); x.State != core.StateDone {
		t.Fatal(x.State, x.Detail)
	}

	made, used := r.events(core.EvGrantMade), r.events(core.EvGrantUsed)
	if len(made) != 1 || len(used) != 1 {
		t.Fatalf("%d made, %d used", len(made), len(used))
	}
	var g core.Grant
	json.Unmarshal(made[0].Payload, &g)
	if g.Tool != "look_up" || g.Class != core.ClassExternalRead || g.Person != "ada" || g.By != "ada" || g.Task != id {
		t.Fatalf("%+v", g)
	}
	var u core.GrantUse
	json.Unmarshal(used[0].Payload, &u)
	if u.Grant != g.ID || u.Task != id || u.CallID == "" {
		t.Fatalf("%+v", u)
	}
	x := r.task(id)
	yes := 0
	for _, st := range x.Steps {
		if c := st.Call; c != nil && c.Approval != nil && c.Approval.Grant == g.ID {
			yes++
		}
	}
	if yes != 1 {
		t.Fatal("the task does not say an always-allow said yes", yes)
	}

	// It is still there after a restart, on the Rules page, with its use.
	kill9(r.daemon)
	r.startDaemon()
	r.waitUp()
	p = r.signIn()
	rules := p.get("/rules")
	if !strings.Contains(rules, `action="/grants/`+g.ID+`/revoke"`) || !strings.Contains(rules, "/tasks/"+id) {
		t.Fatal("the Rules page does not show it", words(rules))
	}
	// A new task of ada's is covered too.
	id2 := r.must(grantTask(use("look_up", look)))
	r.until(10*time.Second, "ran", func() bool { return len(r.sent("look_up")) == 3 })
	r.settled(id2)

	// Taken back: the next one asks again.
	if code, page := p.post("/grants/"+g.ID+"/revoke", nil); code != 200 {
		t.Fatal(code, words(page))
	}
	id3 := r.must(grantTask(use("look_up", look)))
	r.waiting(id3)
	if len(r.sent("look_up")) != 3 {
		t.Fatal("it ran after it was taken back")
	}
	if rv := r.events(core.EvGrantRevoked); len(rv) != 1 || !strings.Contains(string(rv[0].Payload), `"by":"Ada"`) && !strings.Contains(string(rv[0].Payload), `"by":"ada"`) {
		t.Fatalf("%+v", rv)
	}
	if strings.Contains(p.get("/rules"), `action="/grants/`+g.ID+`/revoke"`) {
		t.Fatal("still offered to take back")
	}
}

// Deleting and spending have no
// always-allow, whoever asks for one.
func TestNothingAlwaysAllowsDeletingOrSpending(t *testing.T) {
	r := newGrantRig(t)
	p := r.signIn()
	for _, tool := range []string{"wipe_disk", "buy_thing"} {
		id := r.must(brief(fake.Script{Turns: []fake.Turn{use(tool, tricky), use(tool, tricky), finish()}}))
		for i := 0; i < 2; i++ {
			a := r.waiting(id)
			if alwaysRE.MatchString(p.get("/tasks/" + id)) {
				t.Fatal(tool, "offers an always-allow")
			}
			if err := call(r.data, "POST", "/tasks/"+id+"/decide", daemon.Decision{CallID: a.CallID, Decision: core.Approve, Shown: a.Hash, By: "ada", Always: true}, nil); err == nil {
				t.Fatal(tool, "kept an always-allow")
			}
			if code, _ := p.press(id, "approve", nil); code != 200 {
				t.Fatal(tool, code)
			}
			r.until(5*time.Second, "ran", func() bool { return len(r.sent(tool)) == i+1 })
		}
		r.settled(id)
	}
	if n := len(r.events(core.EvGrantMade)); n != 0 {
		t.Fatal(n, "always-allows kept")
	}
}
