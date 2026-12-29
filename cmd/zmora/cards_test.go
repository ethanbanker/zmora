package main

import (
	"bufio"
	"fmt"
	"net"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"zmora/internal/core"
	"zmora/internal/fake"
)

// The machine Zmora runs on, looked after from a chat, and what a person does on the way:
// cards in the chat that the task waits for and goes on after by itself.

// fakeHost stands in for zmora-host on its socket: it keeps one job for each call, as
// the real one does, and says how it goes.
type fakeHost struct {
	mu    sync.Mutex
	jobs  map[string]*hostJob
	asked []string // every job that was started: action and argument
	ln    net.Listener
}

type hostJob struct {
	act, arg, state, out, url string
	rc                        int
}

func newFakeHost(t *testing.T, sock string) *fakeHost {
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	h := &fakeHost{jobs: map[string]*hostJob{}, ln: ln}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go h.serve(c)
		}
	}()
	return h
}

func (h *fakeHost) serve(c net.Conn) {
	defer c.Close()
	line, _ := bufio.NewReader(c).ReadString('\n')
	f := strings.Fields(line)
	if len(f) < 2 {
		fmt.Fprint(c, "state failed\nrc 2\n--\nCALL ACTION [ARGUMENT]\n")
		return
	}
	call, act, arg := f[0], f[1], ""
	if len(f) > 2 {
		arg = f[2]
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if act == "status" {
		fmt.Fprint(c, "state done\nrc 0\n--\nversion v0.1.1\nservice active\ncloudflared not installed\n")
		return
	}
	j := h.jobs[call]
	if j == nil {
		j = &hostJob{act: act, arg: arg, state: "done", out: act + " done"}
		switch act {
		case "update_check":
			j.out = "v0.1.1 is installed; v0.1.2 is out"
		case "restart", "update_apply":
			j.state = "running" // the test says when Zmora is back
		case "cloudflare_sign_in":
			j.state, j.url = "running", "https://dash.cloudflare.com/argotunnel?aud=&callback=https%3A%2F%2Flogin.cloudflareaccess.org%2Fx"
		}
		h.jobs[call] = j
		h.asked = append(h.asked, strings.TrimSpace(act+" "+arg))
	} else if j.act != act || j.arg != arg {
		fmt.Fprint(c, "state failed\nrc 2\n--\nthis call asked for something else before\n")
		return
	}
	fmt.Fprintf(c, "state %s\n", j.state)
	if j.state != "running" {
		fmt.Fprintf(c, "rc %d\n", j.rc)
	}
	if j.url != "" {
		fmt.Fprintf(c, "url %s\n", j.url)
	}
	fmt.Fprintf(c, "--\n%s\n", j.out)
}

// finish ends the running job for act.
func (h *fakeHost) finish(act, out string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, j := range h.jobs {
		if j.act == act && j.state == "running" {
			j.state, j.out = "done", out
			return true
		}
	}
	return false
}

func (h *fakeHost) started() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.asked...)
}

func newHostRig(t *testing.T) (*rig, *fakeHost, string) {
	r := newPhase2(t)
	kill9(r.daemon)
	sock := r.dir() + "/host.sock"
	h := newFakeHost(t, sock)
	env := "ZMORA_HOST_SOCK=" + sock
	r.startDaemon(env)
	r.waitUp()
	return r, h, env
}

var cardRE = regexp.MustCompile(`data-decision="card-([^"]+)"`)

func TestAChatLooksAfterItsMachineAndGoesOnAfterARestart(t *testing.T) {
	r, h, env := newHostRig(t)
	p := r.signIn()
	check := map[string]string{"action": "update_check"}
	route := map[string]string{"action": "route_address", "address": "zmora.example.com"}
	first := p.said(nil, turnsJSON(use("host_status", map[string]string{}), use("host_upkeep", check), use("host_upkeep", check),
		use("host_upkeep", map[string]string{"action": "restart"}), use("host_web", map[string]string{"action": "cloudflare_sign_in"}),
		use("host_web", route), use("host_web", route), answer("It is looked after.")))
	notNowWeb(r, p, first.ID)
	if !strings.Contains(strings.Join(first.Spec.Capabilities, " "), core.CapHost) {
		t.Fatalf("an owner's chat cannot look after its machine: %v", first.Spec.Capabilities)
	}
	id := first.ID

	// Looking needs no yes. Checking for an update asks once, and the card offers to
	// always allow it; then the next check goes on by itself.
	a := r.waiting(id)
	if a.Tool != core.HostUpkeep || len(h.started()) != 0 {
		t.Fatalf("waits for %s; the helper was asked %v", a.Tool, h.started())
	}
	if m := alwaysRE.FindStringSubmatch(p.get("/tasks/" + id)); m == nil {
		t.Fatal("checking for an update cannot be always allowed")
	}
	if code, page := p.press(id, "approve-always", nil); code != 200 {
		t.Fatal(code, words(page))
	}
	// A restart is another action: it asks.
	r.until(10*time.Second, "the restart asks", func() bool { return strings.Contains(string(r.waiting(id).Input), "restart") })
	a = r.waiting(id)
	if in := string(a.Input); a.Tool != core.HostUpkeep || !strings.Contains(in, "restart") {
		t.Fatalf("waits for %s %s", a.Tool, in)
	}
	if got := strings.Join(h.started(), ","); got != "update_check,update_check" {
		t.Fatalf("the helper did %s", got)
	}
	if code, page := p.press(id, "approve", nil); code != 200 {
		t.Fatal(code, words(page))
	}
	// It restarts: Zmora goes away in the middle of the call and comes back.
	r.until(10*time.Second, "the restart begins", func() bool { return len(h.started()) == 3 })
	kill9(r.daemon)
	h.finish("restart", "it was started again")
	r.startDaemon(env)
	r.waitUp()
	p.base = r.webBase()
	// It goes on with how the restart went, without restarting again, and the next step
	// asks: what changes what the world sees has no always-allow.
	a = r.waiting(id)
	if a.Tool != core.HostWeb {
		t.Fatalf("after the restart it waits for %s", a.Tool)
	}
	if got := strings.Join(h.started(), ","); got != "update_check,update_check,restart" {
		t.Fatalf("after the restart the helper did %s", got)
	}
	if alwaysRE.MatchString(p.get("/tasks/" + id)) {
		t.Fatal("signing in to Cloudflare offers an always-allow")
	}
	if code, page := p.press(id, "approve", nil); code != 200 {
		t.Fatal(code, words(page))
	}
	// Cloudflare's sign-in is a card in the chat, and the task waits for it.
	var page string
	r.until(10*time.Second, "the card", func() bool { page = p.get("/c/" + id); return cardRE.MatchString(page) })
	if !strings.Contains(page, `href="https://dash.cloudflare.com/argotunnel?`) || !strings.Contains(page, "Sign in to Cloudflare") {
		t.Fatalf("the card does not lead to Cloudflare: %s", words(page))
	}
	if x := r.task(id); x.State != core.StateRunning {
		t.Fatalf("while the card is open the task is %s", x.State)
	}
	h.finish("cloudflare_sign_in", "signed in to Cloudflare")
	r.until(10*time.Second, "it goes on", func() bool { return r.task(id).State == core.StateWaiting })
	if cardRE.MatchString(p.get("/c/" + id)) {
		t.Error("the card stays after it was done")
	}
	// The DNS record asks, and asks again the next time.
	for i := 0; i < 2; i++ {
		if a = r.waiting(id); a.Tool != core.HostWeb || alwaysRE.MatchString(p.get("/tasks/"+id)) {
			t.Fatalf("route %d: %s, or it offers an always-allow", i, a.Tool)
		}
		if code, page := p.press(id, "approve", nil); code != 200 {
			t.Fatal(code, words(page))
		}
		r.until(10*time.Second, "routed", func() bool { return len(h.started()) == 5+i })
	}
	if x := r.settled(id); x.State != core.StateDone {
		t.Fatalf("%s %s", x.State, x.Detail)
	}
	if n, u := len(r.events(core.EvGrantMade)), len(r.events(core.EvGrantUsed)); n != 1 || u != 1 {
		t.Errorf("%d always-allows made and %d used, not 1 and 1", n, u)
	}
	if rules := p.get("/rules"); !strings.Contains(rules, "/grants/") || !strings.Contains(rules, "Take back") {
		t.Error("the Rules page does not list the always-allow")
	}
}

func TestOnlyAnOwnersChatHasTheMachine(t *testing.T) {
	r := newPhase2(t) // no helper here
	p := r.signIn()
	x := p.said(nil, turnsJSON(answer("hi")))
	if strings.Contains(strings.Join(x.Spec.Capabilities, " "), core.CapHost) {
		t.Fatal("a chat can look after a machine without the helper")
	}
	sp := brief(fake.Script{Turns: []fake.Turn{use("host_upkeep", map[string]string{"action": "restart"}), finish()}})
	sp.Capabilities = append(sp.Capabilities, core.CapHost)
	if y := r.settled(r.must(sp)); y.State == core.StateDone && !strings.Contains(strings.Join(y.Refused, " "), "chat") {
		t.Fatalf("a task that is not a chat restarted the machine: %s %v", y.State, y.Refused)
	}
}

func TestACardConnectsAnAccountAndTheTaskGoesOn(t *testing.T) {
	r := newPhase2(t)
	m := &fake.WebMCP{Key: accountTestKey, Stream: true}
	m.Offer(fake.WebTool("find", "Looks for an order", true), fake.WebTool("place", "Orders something", false))
	site := httptest.NewServer(m)
	t.Cleanup(site.Close)
	p := r.signIn()
	boots := map[string]string{"text": "boots"}
	first := p.said(nil, turnsJSON(use("connect_account", map[string]string{"address": site.URL + "/mcp", "why": "To look up your order."}),
		use("shop_find", boots), answer("Found it.")))
	id := first.ID
	var page string
	r.until(10*time.Second, "the card", func() bool {
		page = p.get("/c/" + id)
		if x := r.task(id); x.Terminal() {
			t.Fatalf("it ended: %s %s %v %q", x.State, x.Detail, x.Refused, outputs(x))
		}
		return cardRE.MatchString(page)
	})
	call := cardRE.FindStringSubmatch(page)[1]
	at := "/cards/" + id + "/" + call
	if !strings.Contains(page, `action="`+at+`/connect"`) || !strings.Contains(page, "To look up your order.") {
		t.Fatalf("the card: %s", words(page))
	}
	// A wrong key: the card says so, and shows nothing of it.
	p.post(at+"/connect", url.Values{"name": {"Shop"}, "key": {"tok-wrong-wrong"}})
	page = p.get("/c/" + id)
	if !strings.Contains(page, "does not take this key") || strings.Contains(page, "tok-wrong") {
		t.Fatalf("after a wrong key: %s", words(page))
	}
	p.post(at+"/connect", url.Values{"name": {"Shop"}, "key": {accountTestKey}})
	// A connector: its person chooses there what tasks may use.
	page = p.get("/c/" + id)
	if !strings.Contains(page, `action="`+at+`/tools"`) || strings.Contains(page, accountTestKey) {
		t.Fatalf("after connecting: %s", words(page))
	}
	if x := r.task(id); x.Terminal() {
		t.Fatalf("it ended while the card was open: %s %s", x.State, x.Detail)
	}
	p.post(at+"/tools", url.Values{"id": {"shop"}, "use:find": {"auto"}, "use:place": {"ask"}})
	x := r.settled(id)
	if x.State != core.StateDone || m.Seen() != `find {"text":"boots"}` {
		t.Fatalf("%s %s; the server saw %q; %q %v %v", x.State, x.Detail, m.Seen(), outputs(r.task(id)), x.Refused, toolNames(r.task(id)))
	}
	for _, f := range keyIn(r.dir()) {
		if f != "keys.json" {
			t.Errorf("the key is in %s", f)
		}
	}
	if x.WaitedMS <= 0 {
		t.Error("the time on the card counts as work")
	}

	// Not now: the call says so, and nothing is connected.
	second := p.said(&first, turnsJSON(use("connect_account", map[string]string{"service": "github", "why": "For your issues."}), answer("Without it, then.")))
	r.until(10*time.Second, "the card", func() bool {
		page = p.get("/c/" + id)
		if y := r.task(second.ID); y.Terminal() {
			t.Fatalf("it ended: %s %s %q", y.State, y.Detail, outputs(y))
		}
		return cardRE.MatchString(page)
	})
	if !strings.Contains(page, "github.com/settings/personal-access-tokens") {
		t.Errorf("the GitHub card does not say where a key is made: %s", words(page))
	}
	call = cardRE.FindStringSubmatch(page)[1]
	p.post("/cards/"+second.ID+"/"+call+"/skip", url.Values{})
	if y := r.settled(second.ID); y.State != core.StateDone || !strings.Contains(strings.Join(outputs(r.task(second.ID)), "\n"), "chose not to connect") {
		t.Fatalf("after Not now: %s %s", y.State, y.Detail)
	}
}

func toolNames(t core.Task) (n []string) {
	for _, x := range t.Tools {
		n = append(n, x.Name)
	}
	return n
}

// An update replaces the program the task runs in. The task goes on in the new one, with
// how the update went, and the helper is not asked to update twice. A real update stops
// the old program politely (SIGTERM), and a call cut short by that is not an answer; a
// crash (kill -9) leaves no answer at all. Both go on the same way.
func TestAnUpdateFromAChatGoesOnInTheNewProgram(t *testing.T) {
	t.Run("stopped", func(t *testing.T) {
		anUpdateGoesOn(t, func(p *proc) { p.cmd.Process.Signal(syscall.SIGTERM); <-p.died })
	})
	t.Run("crashed", func(t *testing.T) { anUpdateGoesOn(t, kill9) })
}

func anUpdateGoesOn(t *testing.T, stop func(*proc)) {
	r, h, env := newHostRig(t)
	p := r.signIn()
	first := p.said(nil, turnsJSON(use("host_upkeep", map[string]string{"action": "update_apply", "version": "v0.1.2"}), answer("Updated.")))
	notNowWeb(r, p, first.ID)
	id := first.ID
	if a := r.waiting(id); !strings.Contains(string(a.Input), "v0.1.2") {
		t.Fatalf("waits for %s", a.Input)
	}
	if code, page := p.press(id, "approve", nil); code != 200 {
		t.Fatal(code, words(page))
	}
	r.until(10*time.Second, "the update begins", func() bool { return len(h.started()) == 1 })
	stop(r.daemon)
	h.finish("update_apply", "v0.1.2 is installed and answers; v0.1.1 is kept to go back to")
	r.startDaemon(env)
	r.waitUp()
	p.base = r.webBase()
	x := r.settled(id)
	out := strings.Join(outputs(x), "\n")
	if x.State != core.StateDone || !strings.Contains(out, "v0.1.2 is installed") {
		t.Fatalf("%s %s: %q", x.State, x.Detail, out)
	}
	if got := strings.Join(h.started(), ","); got != "update_apply v0.1.2" {
		t.Fatalf("the helper did %s", got)
	}
	// A version that is not one is refused before anything is asked.
	second := p.said(&first, turnsJSON(use("host_upkeep", map[string]string{"action": "update_apply", "version": "v1; rm -rf /"}), answer("No.")))
	if y := r.settled(second.ID); len(h.started()) != 1 || !strings.Contains(strings.Join(outputs(y), " ")+strings.Join(y.Refused, " "), "version") {
		t.Fatalf("a bad version: %s %q %v; helper %v", y.State, outputs(y), y.Refused, h.started())
	}
}

// A key for a web API that is no service known here: asked for on a card in the chat,
// kept where keys are, sent by Zmora to that address only. The model never sees it.
func TestACardKeepsAKeyForAnyAPI(t *testing.T) {
	r := newPhase2(t)
	api := newOutsider(t)
	p := r.signIn()
	x := p.said(nil, turnsJSON(use("connect_account", map[string]string{"api": api.URL + "/v1", "why": "To read your shop's items."}),
		use("shop_read", map[string]string{"path": "/items"}), answer("Read them.")))
	var page string
	r.until(10*time.Second, "the card", func() bool {
		page = p.get("/c/" + x.ID)
		if y := r.task(x.ID); y.Terminal() {
			t.Fatalf("it ended: %s %s %v %q", y.State, y.Detail, y.Refused, outputs(y))
		}
		return cardRE.MatchString(page)
	})
	at := "/cards/" + x.ID + "/" + cardRE.FindStringSubmatch(page)[1]
	if w := words(page); !strings.Contains(w, "Zmora sends the key in Authorization to "+api.URL+"/v1, and nowhere else") || !strings.Contains(page, `name="key" type="password" required`) {
		t.Fatalf("the card: %s", w)
	}
	p.post(at+"/connect", url.Values{"name": {"Shop"}, "key": {accountTestKey}})
	y := r.settled(x.ID)
	if y.State != core.StateDone || !strings.Contains(api.calls(), "GET /v1/items") {
		t.Fatalf("%s %s; the API saw %q; %q", y.State, y.Detail, api.calls(), outputs(r.task(x.ID)))
	}
	if out := strings.Join(outputs(r.task(x.ID)), "\n"); strings.Contains(out, accountTestKey) || !strings.Contains(out, "Fix the gate") {
		t.Errorf("what the model saw: %q", out)
	}
	if strings.Contains(p.get("/c/"+x.ID), accountTestKey) {
		t.Error("the chat shows the key")
	}
	for _, f := range keyIn(r.dir()) {
		if f != "keys.json" {
			t.Errorf("the key is in %s", f)
		}
	}
}
