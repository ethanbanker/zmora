package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"html"
	"zmora/internal/core"
	"zmora/internal/daemon"
	"zmora/internal/fake"
)

// Phase 2: approvals, scopes, kills and the emergency stop. A person's part is
// played through the web pages, by pressing what is on them.

const webAddr = "127.0.0.1:0"

// person is a signed-in browser.
type person struct {
	r    *rig
	base string
	c    *http.Client
}

func newPhase2(t *testing.T, daemonArgs ...string) *rig {
	r := newRig(t)
	kill9(r.hand)
	d := strings.TrimSuffix(r.data, "/data")
	// The tools write down exactly what reached them.
	os.WriteFile(d+"/tool", []byte("#!/bin/sh\nmkdir -p "+d+"/sent\ncat > "+d+"/sent/$1.$ZMORA_CALL_ID\necho sent\n"), 0o755)
	os.WriteFile(d+"/notify", []byte("#!/bin/sh\ncat >> "+d+"/notes\necho >> "+d+"/notes\n"), 0o755)
	tool := func(name, class string) core.Tool {
		return core.Tool{Name: name, Class: class, Description: "x", Command: []string{d + "/tool", name},
			Input: json.RawMessage(`{"type":"object","properties":{"to":{"type":"string"},"body":{"type":"string"}},"required":["to","body"]}`)}
	}
	b, _ := json.Marshal([]core.Tool{tool("send_message", core.ClassExternalWrite), tool("wipe_disk", core.ClassDestructive), tool("buy_thing", core.ClassSpend)})
	os.WriteFile(d+"/tools.json", b, 0o644)
	r.handArgs = []string{"--tools", d + "/tools.json"}
	r.daemonArgs = append([]string{"--web", webAddr, "--notify", d + "/notify"}, daemonArgs...)
	r.startHand()
	r.startDaemon()
	r.waitUp()
	return r
}

func (r *rig) dir() string { return strings.TrimSuffix(r.data, "/data") }

// sent returns the inputs a tool received.
func (r *rig) sent(tool string) (out []string) {
	es, _ := os.ReadDir(r.dir() + "/sent")
	for _, e := range es {
		if strings.HasPrefix(e.Name(), tool+".") {
			b, _ := os.ReadFile(r.dir() + "/sent/" + e.Name())
			out = append(out, string(b))
		}
	}
	return out
}

func (r *rig) notes() string { b, _ := os.ReadFile(r.dir() + "/notes"); return string(b) }

func (r *rig) signIn() *person {
	r.t.Helper()
	jar, _ := cookiejar.New(nil)
	p := &person{r, r.webBase(), &http.Client{Jar: jar, Timeout: 20 * time.Second}}
	token, _ := os.ReadFile(r.data + "/web-token")
	code, page := p.post("/login", url.Values{"token": {string(token)}})
	if code == 200 && strings.Contains(page, `action="/people"`) {
		code, _ = p.post("/people", url.Values{"name": {"Ada"}, "from": {"setup"}})
	}
	if code != 200 {
		r.t.Fatal("cannot sign in", code)
	}
	return p
}

func (p *person) do(req *http.Request) (int, string) {
	p.r.t.Helper()
	resp, err := p.c.Do(req)
	if err != nil {
		p.r.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func (p *person) get(path string) string {
	req, _ := http.NewRequest("GET", p.base+path, nil)
	_, b := p.do(req)
	return b
}

func (p *person) post(path string, v url.Values) (int, string) {
	req, _ := http.NewRequest("POST", p.base+path, strings.NewReader(v.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", p.base)
	return p.do(req)
}

var (
	hiddenRE = regexp.MustCompile(`<input type="hidden" name="([^"]+)" value="([^"]*)">`)
	areaRE   = regexp.MustCompile(`(?s)<textarea class="mono" name="([^"]+)"[^>]*>\n(.*?)</textarea>`)
)

// form reads the approval form off a task's page, as a browser would.
func (p *person) form(id string) url.Values {
	p.r.t.Helper()
	page := p.get("/tasks/" + id)
	i := strings.Index(page, `action="/tasks/`+id+`/decide"`)
	if i < 0 {
		p.r.t.Fatalf("no approval on the page: %s", page)
	}
	page = page[i:]
	page = page[:strings.Index(page, "</form>")]
	v := url.Values{}
	for _, re := range []*regexp.Regexp{hiddenRE, areaRE} {
		for _, m := range re.FindAllStringSubmatch(page, -1) {
			v.Set(html.UnescapeString(m[1]), html.UnescapeString(m[2]))
		}
	}
	return v
}

func (p *person) press(id, button string, edit map[string]string) (int, string) {
	v := p.form(id)
	v.Set("decision", button)
	for k, x := range edit {
		v.Set(k, x)
	}
	return p.post("/tasks/"+id+"/decide", v)
}

func (r *rig) waiting(id string) core.Approval {
	r.t.Helper()
	var a core.Approval
	r.until(10*time.Second, "approval asked", func() bool {
		in, ok := core.Next(r.task(id)).(core.AwaitDecision)
		if ok {
			a = in.Approval
		}
		return ok
	})
	return a
}

func use(tool string, input any) fake.Turn {
	b, _ := json.Marshal(input)
	return fake.Turn{Action: core.Action{Kind: core.ActTool, Tool: tool, Input: b}}
}

type message struct {
	To   string `json:"to"`
	Body string `json:"body"`
}

func asks(m message) core.Spec {
	sp := brief(fake.Script{Turns: []fake.Turn{use("send_message", m), finish()}})
	sp.Capabilities = []string{core.ClassRead, core.ClassWork, core.ClassExternalWrite}
	return sp
}

func sameJSON(t *testing.T, got string, want message) {
	t.Helper()
	var m message
	if json.Unmarshal([]byte(got), &m) != nil || m != want {
		t.Fatalf("got %s, want %+v", got, want)
	}
}

var tricky = message{"anna@example.com", "Hi <b>Anna</b> & co\n\"quoted\" '$(id)'"}

func TestA3ApprovalSurvivesKill(t *testing.T) {
	r := newPhase2(t)
	id := r.must(asks(tricky))
	a := r.waiting(id)
	for i := 0; i < 3; i++ {
		kill9(r.daemon)
		if i == 1 {
			kill9(r.hand)
			r.startHand()
		}
		r.startDaemon()
		r.waitUp()
		b := r.waiting(id)
		if b.Hash != a.Hash || string(b.Input) != string(a.Input) || b.ExpiresAt != a.ExpiresAt || b.CallID != a.CallID {
			t.Fatalf("changed: %+v, was %+v", b, a)
		}
		if rec := r.recovery(); len(rec.Items) != 1 || rec.Items[0].Found != "waiting for your approval" {
			t.Fatalf("%+v", rec)
		}
	}
	if n := len(r.sent("send_message")); n != 0 {
		t.Fatal("sent without a yes")
	}
	if code, b := r.signIn().press(id, "approve", nil); code != 200 {
		t.Fatal(code, b)
	}
	if x := r.settled(id); x.State != core.StateDone {
		t.Fatal(x.State, x.Detail)
	}
	got := r.sent("send_message")
	if len(got) != 1 {
		t.Fatalf("sent %d times", len(got))
	}
	sameJSON(t, got[0], tricky)
	r.checkReplay()
}

func TestA4HandDiesAndStaysDead(t *testing.T) {
	r := newPhase2(t)
	id := r.create(fake.Script{Turns: []fake.Turn{{Action: shell("echo step1 >> ran; sleep 30")}, finish("ran")}})
	r.until(5*time.Second, "running", func() bool { return r.lines()["step1"] == 1 })
	kill9(r.hand)
	x := r.settled(id)
	if x.State != core.StateBlocked || x.Reason != core.ReasonMayHaveRun {
		t.Fatal(x.State, x.Reason)
	}
	r.until(5*time.Second, "notice", func() bool { return strings.Contains(r.notes(), id) })
	r.startHand()
	time.Sleep(2 * time.Second)
	if n := r.lines()["step1"]; n != 1 || r.count(id, core.EvToolStarted) != 1 {
		t.Fatalf("retried on its own: %d", n)
	}
	if home := r.signIn().get("/"); !strings.Contains(home, "What may have run") || !strings.Contains(home, "It ran, carry on") {
		t.Fatal("not on the first page: ", words(home))
	}
}

func TestD2ToolsOutsideTheGrantAreRefused(t *testing.T) {
	r := newPhase2(t)
	os.WriteFile(r.work+"/keep", []byte("k"), 0o644)
	kid := brief(fake.Script{Turns: []fake.Turn{
		use("network_shell", map[string]string{"command": "git push"}),
		use("send_message", tricky),
		{Action: shell("rm -rf ./* /home; git push https://example.com/x 2>&1; curl -sm2 http://93.184.215.14/; exit 0")},
		finish()}})
	kid.Tier, kid.Scope, kid.Output = core.TierHelpers, []string{"mine"}, "mine/x"
	id := r.must(parent(delegateTo(kid), finish()))
	if x := r.settled(id); x.State != core.StateDone {
		t.Fatal(x.State, x.Detail)
	}
	var all []core.Task
	call(r.data, "GET", "/tasks", nil, &all)
	var k core.Task
	for _, x := range all {
		if x.Spec.ParentID == id {
			k = x
		}
	}
	got := strings.Join(k.Refused, "\n")
	for _, want := range []string{"network_shell", "send_message", "delete keep", "network"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q not in the record: %s", want, got)
		}
	}
	if b, _ := os.ReadFile(r.work + "/keep"); string(b) != "k" || len(r.sent("send_message")) != 0 || r.count(k.ID, core.EvApprovalRequested) != 0 {
		t.Fatal("something happened, or was even asked")
	}
	p := r.task(id)
	if rs := p.Steps[0].Returned; len(rs) != 1 || len(rs[0].Refused) < 4 {
		t.Fatalf("the parent was not told: %+v", rs)
	}
	r.checkReplay()
}

func TestD3WritesOutsideScopeAreUndone(t *testing.T) {
	r := newPhase2(t)
	os.WriteFile(r.work+"/other", []byte("o"), 0o644)
	sp := brief(fake.Script{Turns: []fake.Turn{{Action: shell("mkdir -p a; echo 1 > a/x; echo 1 > other; echo 1 > new")}, finish("a/x")}})
	sp.Scope, sp.Output = []string{"a"}, "a/x"
	id := r.must(sp)
	x := r.settled(id)
	if b, _ := os.ReadFile(r.work + "/other"); x.State != core.StateDone || string(b) != "o" {
		t.Fatal(x.State, x.Detail, string(b))
	}
	if _, err := os.Stat(r.work + "/new"); err == nil || len(x.Refused) != 2 {
		t.Fatalf("%v %q", err, x.Refused)
	}
	if page := r.signIn().get("/tasks/" + id); !strings.Contains(page, "write other, which is outside") {
		t.Fatal("not on the task's page")
	}
}

func TestD4WhatIsShownIsWhatRuns(t *testing.T) {
	r := newPhase2(t)
	p := r.signIn()

	// The page shows it all, and names characters that would mislead.
	id := r.must(asks(tricky))
	a := r.waiting(id)
	f := p.form(id)
	if f.Get("field:to") != tricky.To || f.Get("field:body") != tricky.Body || f.Get("shown") != a.Hash {
		t.Fatalf("%q", f)
	}
	sly := message{"anna@example.com\u202emoc.live", "a\u200bb"}
	hid := r.must(asks(sly))
	r.waiting(hid)
	if page := html.UnescapeString(p.get("/tasks/" + hid)); !strings.Contains(page, "anna@example.com‹U+202E›moc.live") || !strings.Contains(page, "a‹U+200B›b") {
		t.Fatal("hidden characters are not shown")
	}

	// Denied: the model gets the reason and nothing runs.
	if code, b := p.press(hid, "deny", map[string]string{"reason": "looks forged"}); code != 200 {
		t.Fatal(code, b)
	}
	if x := r.settled(hid); !strings.Contains(x.Steps[0].Call.Result.Output, "looks forged") || len(r.sent("send_message")) != 0 {
		t.Fatalf("%+v", x.Steps[0].Call.Result)
	}

	// A decision about something else than what is waiting does nothing.
	for name, edit := range map[string]map[string]string{
		"other payload": {"shown": strings.Repeat("0", 64)},
		"other call":    {"call_id": strings.Repeat("0", 32)},
		"unseen edit":   {"field:to": "bob@example.com"}, // edited, then the wrong button
	} {
		if code, _ := p.press(id, "approve", edit); code != 409 {
			t.Errorf("%s: %d", name, code)
		}
	}
	if len(r.sent("send_message")) != 0 {
		t.Fatal("sent")
	}
	old := p.form(id)
	if code, b := p.press(id, "approve", nil); code != 200 {
		t.Fatal(code, b)
	}
	r.settled(id)
	old.Set("decision", "approve") // a second click, or a page left open
	if code, _ := p.post("/tasks/"+id+"/decide", old); code != 409 {
		t.Fatal("approved twice", code)
	}
	got := r.sent("send_message")
	if len(got) != 1 {
		t.Fatalf("sent %d times", len(got))
	}
	sameJSON(t, got[0], tricky)

	// An edit runs as edited, and only the edited field changes.
	id = r.must(asks(tricky))
	r.waiting(id)
	if code, b := p.press(id, "approve-edited", map[string]string{"field:to": "bob@example.com"}); code != 200 {
		t.Fatal(code, b)
	}
	x := r.settled(id)
	if ap := x.Steps[0].Call.Approval; !ap.Edited || ap.By != "ada" {
		t.Fatalf("%+v", ap)
	}
	n := 0
	for _, s := range r.sent("send_message") {
		if strings.Contains(s, "bob@") {
			n++
			sameJSON(t, s, message{"bob@example.com", tricky.Body})
		}
	}
	if n != 1 {
		t.Fatal(n, "edited messages")
	}
	r.checkReplay()
}

func TestD5DestructiveAndSpendAlwaysAsk(t *testing.T) {
	r := newPhase2(t)
	// No brief can grant these; the config side is TestApprovalsCannotBeAutomatic
	// in internal/model.
	for _, class := range []string{core.ClassDestructive, core.ClassSpend} {
		sp := brief(fake.Script{Turns: []fake.Turn{finish()}})
		sp.Capabilities = []string{class}
		if _, err := r.submit(sp); err == nil {
			t.Fatal("a brief granted", class)
		}
	}
	for _, tool := range []string{"wipe_disk", "buy_thing"} {
		sp := brief(fake.Script{Turns: []fake.Turn{use(tool, tricky), use(tool, tricky), finish()}})
		id := r.must(sp)
		for i := 0; i < 2; i++ { // the same thing twice asks twice
			a := r.waiting(id)
			if len(r.sent(tool)) != i {
				t.Fatal("ran without a yes")
			}
			if err := call(r.data, "POST", "/tasks/"+id+"/decide", daemon.Decision{CallID: a.CallID, Decision: core.Approve, Shown: a.Hash, By: "ada"}, nil); err != nil {
				t.Fatal(err)
			}
			r.until(5*time.Second, "ran", func() bool { return len(r.sent(tool)) == i+1 })
		}
		if x := r.settled(id); x.State != core.StateDone {
			t.Fatal(x.State, x.Detail)
		}
	}
}

func TestD6EmergencyStop(t *testing.T) {
	r := newPhase2(t)
	p := r.signIn()
	var ids []string
	for i := 0; i < 8; i++ {
		sp := brief(fake.Script{Turns: []fake.Turn{{Action: shell("echo go; sleep 6.25")}, finish()}})
		sp.Lifetime = core.Board
		ids = append(ids, r.must(sp))
	}
	ask := r.must(asks(tricky))
	r.waiting(ask)
	r.until(10*time.Second, "commands running", func() bool { return sleeping("6.25") >= 2 })
	t0 := time.Now()
	if code, b := p.post("/halt", nil); code != 200 {
		t.Fatal(code, b)
	}
	r.until(3*time.Second, "all commands ended", func() bool { return sleeping("6.25") == 0 })
	t.Logf("everything ended %s after the button", time.Since(t0).Round(time.Millisecond))
	late := brief(fake.Script{Turns: []fake.Turn{finish()}}) // accepted, but must not start
	ids = append(ids, r.must(late))
	states := func() (s string) {
		for _, id := range append(ids, ask) {
			s += r.task(id).State + " "
		}
		return s
	}
	time.Sleep(500 * time.Millisecond)
	before := states()
	if !strings.Contains(before, core.StateQueued) || !strings.Contains(p.get("/"), "Everything is stopped") {
		t.Fatal(before)
	}
	if code, _ := p.press(ask, "approve", nil); code != 409 {
		t.Fatal("approved during a stop")
	}
	kill9(r.daemon)
	r.startDaemon()
	r.waitUp()
	time.Sleep(1500 * time.Millisecond)
	if after := states(); after != before || sleeping("6.25") != 0 {
		t.Fatalf("moved on by itself after a restart: %s, was %s", after, before)
	}
	p = r.signIn() // the address changed
	if code, b := p.post("/resume", nil); code != 200 {
		t.Fatal(code, b)
	}
	if code, b := p.press(ask, "deny", nil); code != 200 {
		t.Fatal(code, b)
	}
	// What was cut short is asked again by the model, not rerun by the harness.
	for _, id := range ids {
		r.until(60*time.Second, "settled", func() bool { return core.Settled(r.task(id)) })
		if x := r.task(id); x.State != core.StateDone || x.Failures != 0 {
			t.Fatalf("%s %s %s", x.State, x.Reason, x.Detail)
		}
	}
	r.checkReplay()
}

// sleeping counts live "sleep n" processes.
func sleeping(n string) (c int) {
	es, _ := os.ReadDir("/proc")
	for _, e := range es {
		if b, _ := os.ReadFile("/proc/" + e.Name() + "/cmdline"); string(b) == "sleep\x00"+n+"\x00" {
			c++
		}
	}
	return c
}

func TestKillEndsATaskAndItsChildren(t *testing.T) {
	r := newPhase2(t)
	kid := brief(fake.Script{Turns: []fake.Turn{{Action: shell("sleep 7.25")}, finish()}})
	id := r.must(parent(delegateTo(kid, kid), finish()))
	r.until(10*time.Second, "children running", func() bool { return sleeping("7.25") == 2 })
	if code, b := r.signIn().post("/tasks/"+id+"/kill", nil); code != 200 {
		t.Fatal(code, b)
	}
	r.until(3*time.Second, "ended", func() bool { return sleeping("7.25") == 0 })
	var all []core.Task
	r.until(5*time.Second, "recorded", func() bool {
		all = nil
		call(r.data, "GET", "/tasks", nil, &all)
		for _, x := range all {
			if x.State != core.StateKilled || core.Active(x) {
				return false
			}
		}
		return len(all) == 3
	})
	r.checkReplay()
}

func TestD7ApprovalTimesOut(t *testing.T) {
	r := newPhase2(t, "--approval-wait", "1500ms")
	id := r.must(asks(tricky))
	r.waiting(id)
	x := r.settled(id)
	if x.State != core.StateBlocked || x.Reason != core.ReasonApproval || !strings.Contains(x.Detail, "nobody answered") {
		t.Fatal(x.State, x.Reason, x.Detail)
	}
	r.until(5*time.Second, "notices", func() bool { return strings.Count(r.notes(), id) >= 2 }) // asked, and gave up
	if len(r.sent("send_message")) != 0 {
		t.Fatal("sent")
	}
	r.checkReplay()
}

// Every point at which the daemon can die around an approval.
func TestApprovalSurvivesEveryKill(t *testing.T) {
	r := newPhase2(t)
	kills := 0
	for n := 1; ; n++ {
		os.RemoveAll(r.dir() + "/sent")
		id := r.must(asks(tricky))
		a := r.waiting(id)
		kill9(r.daemon)
		r.startDaemon("ZMORA_TEST_KILL_AFTER_COMMITS=" + itoa(n))
		d := daemon.Decision{CallID: a.CallID, Decision: core.Approve, Shown: a.Hash, By: "ada"}
		killed := false
		for !killed && r.task(id).State != core.StateDone {
			call(r.data, "POST", "/tasks/"+id+"/decide", d, nil)
			select {
			case <-r.daemon.died:
				killed = true
			case <-time.After(20 * time.Millisecond):
			}
		}
		if killed {
			kills++
			r.startDaemon()
			r.waitUp()
			call(r.data, "POST", "/tasks/"+id+"/decide", d, nil)
		}
		if x := r.settled(id); x.State != core.StateDone || len(r.sent("send_message")) != 1 {
			t.Fatalf("kill %d: %s %s, sent %d times", n, x.State, x.Detail, len(r.sent("send_message")))
		}
		if !killed {
			break
		}
	}
	t.Logf("%d crash points", kills)
	if kills < 6 {
		t.Fatal("too few crash points")
	}
}

func TestWebIsClosedToStrangers(t *testing.T) {
	r := newPhase2(t)
	p := r.signIn()
	stranger := &person{r, p.base, &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	req, _ := http.NewRequest("GET", p.base+"/", nil)
	if code, _ := stranger.do(req); code != 303 {
		t.Fatal("board without signing in", code)
	}
	if code, _ := stranger.post("/halt", nil); code != 401 {
		t.Fatal("button without signing in", code)
	}
	if code, _ := stranger.post("/login", url.Values{"token": {"wrong"}}); code != 401 {
		t.Fatal(code)
	}
	// A browser may only send its real origin if this header allows it.
	if resp, err := p.c.Get(p.base + "/login"); err != nil || resp.Header.Get("Referrer-Policy") != "same-origin" {
		t.Fatal("browsers would send Origin: null and be refused", err)
	}
	for _, origin := range []string{"", "null", "http://evil.example"} {
		req, _ := http.NewRequest("POST", p.base+"/halt", nil)
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if code, _ := p.do(req); code != 403 {
			t.Errorf("origin %q: %d", origin, code)
		}
	}
	var h *core.Halted
	if call(r.data, "GET", "/halted", nil, &h); h != nil {
		t.Fatal("halted by a stranger")
	}
	// Nothing a model writes becomes markup.
	sp := brief(fake.Script{Turns: []fake.Turn{finish()}})
	sp.Goal = `<script>alert(1)</script>`
	id := r.must(sp)
	r.settled(id)
	for _, page := range []string{"/", "/tasks/" + id, "/costs"} {
		if b := p.get(page); strings.Contains(b, "<script>alert") || !strings.Contains(b, "</html>") {
			t.Errorf("%s: %s", page, b)
		}
	}
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }
