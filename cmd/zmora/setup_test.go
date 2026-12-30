package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"zmora/internal/core"
	"zmora/internal/store"
)

// Phase 3: setting it up in the browser, fallback, budgets and engine modes,
// with stand-in servers for the providers.

// server is a model server that can be taken away in several ways.
type server struct {
	*httptest.Server
	calls, polls, listed atomic.Int32
	mode                 atomic.Value // of its status page
	broken               atomic.Bool
	delay                atomic.Int64
	last                 atomic.Value // the newest request, as text
	reads                atomic.Int32 // how many more times it reads records well
	fibs                 atomic.Int32 // how many more times it takes a draft for settled
	garbled              atomic.Bool  // the next answer cannot be read
	refuse               atomic.Bool  // it declines, as a provider's safety rules do
}

func newServer(t *testing.T) *server {
	s := &server{}
	s.mode.Store("ready")
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/status":
			s.polls.Add(1)
			fmt.Fprintf(w, `{"engine":{"mode":%q}}`, s.mode.Load())
		case s.broken.Load():
			http.Error(w, `{"error":{"message":"it is broken"}}`, 503)
		case r.URL.Path == "/v1/models":
			s.listed.Add(1)
			io.WriteString(w, `{"data":[{"id":"small-model"},{"id":"large-model"}]}`)
		default:
			s.calls.Add(1)
			b, _ := io.ReadAll(r.Body)
			s.last.Store(string(b))
			select {
			case <-time.After(time.Duration(s.delay.Load())):
			case <-r.Context().Done():
				return
			}
			if s.refuse.Load() && !strings.Contains(string(b), "You read records of finished tasks") {
				io.WriteString(w, `data: {"model":"small-model","choices":[{"delta":{"refusal":"I cannot help with that."}}]}`+"\n\n"+
					`data: {"model":"small-model","choices":[{"finish_reason":"stop","delta":{}}],"usage":{"prompt_tokens":1000,"completion_tokens":7}}`+"\n\n")
				return
			}
			if s.garbled.Swap(false) {
				io.WriteString(w, `data: {"model":"small-model","choices":[{"finish_reason":"tool_calls","delta":{"tool_calls":[{"index":0,"function":{"name":"complete","arguments":"{\"summ"}}]}}],"usage":{"prompt_tokens":1000,"completion_tokens":100}}`+"\n\n")
				return
			}
			if s.reads.Load() > 0 && strings.Contains(string(b), "You read records of finished tasks") {
				s.reads.Add(-1)
				io.WriteString(w, readWell(string(b), &s.fibs))
				return
			}
			io.WriteString(w, `data: {"model":"small-model","choices":[{"finish_reason":"tool_calls","delta":{"tool_calls":[{"index":0,"function":{"name":"complete","arguments":"{\"summary\":\"done\",\"evidence\":{\"looked\":\"yes\"}}"}}]}}],"usage":{"prompt_tokens":1000,"completion_tokens":100}}`+"\n\n")
		}
	}))
	t.Cleanup(s.Close)
	return s
}

// newFresh is a daemon as a stranger first starts it: with nothing.
func newFresh(t *testing.T) *rig {
	r := newRig(t)
	os.WriteFile(r.dir()+"/notify", []byte("#!/bin/sh\ncat >> "+r.dir()+"/notes\necho >> "+r.dir()+"/notes\n"), 0o755)
	r.startReal()
	return r
}

func (r *rig) startReal(env ...string) {
	r.daemon = r.spawn(env, "daemon", "--data", r.data, "--hand", "http://"+r.ad, "--hand-token-file", r.hdir+"/token", "--web", webAddr, "--notify", r.dir()+"/notify")
	r.waitUp()
}

func (p *person) must(path string, kv ...string) string {
	p.r.t.Helper()
	v := url.Values{}
	for i := 0; i < len(kv); i += 2 {
		v.Add(kv[i], kv[i+1])
	}
	code, page := p.post(path, v)
	if code != 200 {
		p.r.t.Fatalf("%s: %d\n%s", path, code, words(page))
	}
	return page
}

var tag = regexp.MustCompile(`(?s)<(script|style|template|svg).*?</(script|style|template|svg)>|<[^>]*>`)

func words(page string) string {
	return strings.Join(strings.Fields(tag.ReplaceAllString(page, " ")), " ")
}

// provider adds one through its form, as metered or free.
func (p *person) provider(name, address string, metered bool, more ...string) {
	p.r.t.Helper()
	kv := []string{"field:name", name, "field:url", address + "/v1", "field:slots", "2", "field:sleeps", "No", "kind", "local"}
	if metered {
		kv[9] = "compatible"
		kv = append(kv, "field:billing", "It charges by use", "field:key", "sk-test")
	}
	p.must("/providers", append(kv, more...)...)
}

func (p *person) chain(tier, how string, steps ...string) {
	p.r.t.Helper()
	kv := []string{"on_fallback", how}
	for _, id := range steps {
		price := ""
		if strings.HasPrefix(id, "paid") {
			price = "1"
		}
		kv = append(kv, "provider", id, "model", "small-model", "max_tokens", "", "temperature", "", "price_in", price, "price_out", price)
	}
	p.must("/chains/"+tier, kv...)
}

func plain(tier, lifetime string) core.Spec {
	return core.Spec{Goal: "g", Brief: "b", Tier: tier, Lifetime: lifetime, Scope: []string{"."}, Output: core.ReadOnly, Verification: "by eye"}
}

func TestAStrangerSetsItUpInTheBrowser(t *testing.T) {
	r := newFresh(t)
	box := newServer(t)
	jar, _ := cookiejar.New(nil)
	p := &person{r, r.webBase(), &http.Client{Jar: jar, Timeout: 20 * time.Second}}
	token, _ := os.ReadFile(r.data + "/web-token")

	see := func(page, what string) {
		t.Helper()
		if !strings.Contains(words(page), what) {
			t.Fatalf("no %q in: %s", what, words(page))
		}
	}
	see(p.get("/"), "This one is new") // it says where the code is, before anything else
	see(p.must("/login", "token", string(token)), "What should it call you?")
	see(p.get("/costs"), "What should it call you?") // nowhere else to go yet
	see(p.must("/people", "name", "Mara", "from", "setup"), "What should do the thinking?")

	// A wrong address is said so, on the form, and what was typed stays.
	page := p.must("/providers", "kind", "local", "from", "setup", "field:name", "My box", "field:url", "http://127.0.0.1:1/v1", "field:slots", "2", "field:sleeps", "No")
	if !strings.Contains(page, "http://127.0.0.1:1/v1") || strings.Contains(words(page), "It works") {
		t.Fatal(words(page))
	}
	if code, page := p.post("/providers", url.Values{"kind": {"local"}, "field:name": {""}, "field:slots": {"no"}}); code != 409 || !strings.Contains(words(page), "Give it a name") {
		t.Fatal(code, words(page))
	}
	p.must("/providers/my-box", "field:name", "My box", "field:url", box.URL+"/v1", "field:slots", "2", "field:sleeps", "No", "from", "setup")
	page = p.get("/setup")
	if !strings.Contains(page, `<option value="my-box|small-model"`) {
		t.Fatal("the models it has are not offered")
	}

	for _, tier := range []string{"orchestrator", "local", "worker", "deep"} {
		p.must("/chains/"+tier, "from", "setup", "on_fallback", "tell", "provider", "my-box", "model", "small-model")
	}
	p.must("/tasks", "goal", "say hello", "brief", "b", "tier", "worker", "scope", ".", "output", "read-only", "verification", "I will look")
	r.until(10*time.Second, "the first task done", func() bool {
		var ts []core.Task
		call(r.data, "GET", "/tasks", nil, &ts)
		return len(ts) == 1 && ts[0].State == core.StateDone && ts[0].Profile == "mara"
	})
	for _, path := range []string{"/", "/costs", "/health", "/schedules", "/skills", "/memory", "/providers", "/people", "/setup", "/providers/my-box", "/providers/new?kind=anthropic"} {
		if page := p.get(path); !strings.Contains(page, "</html>") {
			t.Errorf("%s: %s", path, words(page))
		}
	}
	// All of it is there after a crash.
	kill9(r.daemon)
	r.startReal()
	p.base = r.webBase()
	see(p.get("/providers"), "My box")
}

func (r *rig) webBase() string {
	log, _ := os.ReadFile(r.dir() + "/log")
	ms := regexp.MustCompile(`web UI on (http://[0-9.:]+)`).FindAllSubmatch(log, -1)
	if len(ms) == 0 {
		r.t.Fatal("no web UI")
	}
	return string(ms[len(ms)-1][1])
}

var tokenRE = regexp.MustCompile(`\b[a-z2-7]{32}\b`)

// Two people share the program and nothing else, unless one shares a provider.
func TestPeopleAreKeptApart(t *testing.T) {
	r := newFresh(t)
	box := newServer(t)
	ada := r.signIn()
	ada.provider("Paid one", box.URL, true)
	ada.provider("Box", box.URL, false)
	ada.must("/budget", "daily_usd", "5")
	ada.chain("worker", "tell", "box")
	id := r.must(plain(core.TierOrchestrator, core.Board))
	r.settled(id)

	token := tokenRE.FindString(words(ada.must("/people", "name", "Ben", "owner", "false")))
	if token == "" {
		t.Fatal("no token was shown")
	}
	jar, _ := cookiejar.New(nil)
	ben := &person{r, ada.base, &http.Client{Jar: jar, Timeout: 20 * time.Second}}
	ben.must("/login", "token", token)

	for _, path := range []string{"/", "/costs", "/health", "/providers", "/people", "/schedules", "/?profile=ada", "/costs?profile=ada"} {
		if page := ben.get(path); strings.Contains(page, id) || strings.Contains(page, "Paid one") || strings.Contains(strings.ToLower(words(page)), "ada") {
			t.Errorf("%s shows ben something of ada's: %s", path, words(page))
		}
	}
	for _, x := range []struct {
		path string
		v    url.Values
	}{
		{"/tasks/" + id + "/kill", nil}, {"/tasks/" + id + "/resolve", url.Values{"decision": {"fail"}}}, {"/resume", nil},
		{"/providers/box/remove", nil}, {"/providers/box/enabled", url.Values{"enabled": {"false"}}}, {"/providers/box/shared", url.Values{"shared": {"true"}}},
		{"/providers/box", url.Values{"field:name": {"mine"}}}, {"/providers/box/test", nil}, {"/providers/adopt", url.Values{"id": {"/root/.claude"}}},
		{"/providers", url.Values{"kind": {"local"}, "field:name": {"x"}, "field:url": {"http://169.254.169.254/v1"}, "field:slots": {"1"}}},
		{"/providers", url.Values{"kind": {"claude-code"}, "field:name": {"x"}, "field:login_dir": {r.dir()}, "field:slots": {"1"}}},
		{"/chains/worker", url.Values{"provider": {"box"}, "model": {"small-model"}, "on_fallback": {"tell"}}},
		{"/people", url.Values{"name": {"eve"}}}, {"/people/ada/remove", nil},
	} {
		if code, page := ben.post(x.path, x.v); code < 400 {
			t.Errorf("ben could %s %v: %d %s", x.path, x.v, code, words(page))
		}
	}
	if code, _ := ben.post("/people/ada/token", nil); code != 403 {
		t.Fatal("ben could replace ada's token")
	}
	// He lost his token: a new one works, the old one and its session do not.
	fresh := tokenRE.FindString(words(ada.must("/people/ben/token")))
	if page := ben.get("/"); fresh == "" || fresh == token || !strings.Contains(words(page), "Sign in") {
		t.Fatal("the old session still works: ", words(page))
	}
	if code, _ := ben.post("/login", url.Values{"token": {token}}); code == 200 {
		t.Fatal("the old token still works")
	}
	ben.must("/login", "token", fresh)
	// Shared with a limit, it is his to use, up to that limit.
	if code, _ := ada.post("/providers/paid-one/shared", url.Values{"shared": {"true"}}); code < 400 {
		t.Fatal("shared without a limit")
	}
	ada.must("/providers/paid-one", "field:name", "Paid one", "field:url", box.URL+"/v1", "field:slots", "2", "field:billing", "It charges by use", "field:shared_daily_usd", "2", "field:sleeps", "No")
	ada.must("/providers/paid-one/shared", "shared", "true")
	ben.chain("worker", "tell", "paid-one")
	var out struct{ ID string }
	submit := func() core.Task {
		t.Helper()
		b := mustJSON(plain(core.TierOrchestrator, core.Board))
		if err := call(r.data, "POST", "/tasks", map[string]any{"profile": "ben", "spec": b}, &out); err != nil {
			t.Fatal(err)
		}
		return r.settled(out.ID)
	}
	if x := submit(); x.State != core.StateBlocked || !strings.Contains(x.Detail, "budget") {
		t.Fatalf("no budget of his own, yet %s %s", x.State, x.Detail)
	}
	ben.must("/budget", "daily_usd", "1")
	if x := submit(); x.State != core.StateDone {
		t.Fatalf("%s %s", x.State, x.Detail)
	}
	// Gone means gone: no session, no provider use.
	ada.must("/people/ben/remove")
	if page := ben.get("/"); !strings.Contains(words(page), "Sign in") {
		t.Fatal("ben is still in: ", words(page))
	}
}

// E1, C6 in part: a fallback is made only as configured and always said.
func TestFallbackIsNeverSilent(t *testing.T) {
	r := newFresh(t)
	first, second := newServer(t), newServer(t)
	p := r.signIn()
	p.provider("Box", first.URL, false)
	p.provider("Paid two", second.URL, true)
	p.must("/budget", "daily_usd", "5")
	p.chain("worker", "tell", "box", "paid-two")
	run := func() core.Task { return r.settled(r.must(plain(core.TierOrchestrator, core.Ephemeral))) }
	if x := run(); x.State != core.StateDone || second.calls.Load() != 0 {
		t.Fatalf("%s %s", x.State, x.Detail)
	}
	first.broken.Store(true)
	x := run()
	if x.State != core.StateDone || second.calls.Load() != 1 {
		t.Fatalf("%s %s; %d calls", x.State, x.Detail, second.calls.Load())
	}
	if !strings.Contains(x.StoodIn, "Box") {
		t.Errorf("the task does not say that another did it: %q", x.StoodIn)
	}
	r.until(5*time.Second, "a notice about the paid fallback", func() bool {
		return strings.Contains(r.notes(), "Paid two") || strings.Contains(r.notes(), "paid-two")
	})
	if r.count("", core.EvFallback) == 0 || !strings.Contains(words(p.get("/health")), "Paid two") {
		t.Fatal("the fallback is not on record")
	}
	// Asking first: nothing is spent until the yes, and the yes is for this task.
	p.chain("worker", "ask", "box", "paid-two")
	x = run()
	if x.State != core.StateBlocked || x.Reason != core.ReasonFallback || second.calls.Load() != 1 {
		t.Fatalf("%s %s %s", x.State, x.Reason, x.Detail)
	}
	p.must("/tasks/"+x.ID+"/resolve", "decision", "allow")
	if x = r.settled(x.ID); x.State != core.StateDone || second.calls.Load() != 2 {
		t.Fatalf("%s %s", x.State, x.Detail)
	}
	if x = run(); x.State != core.StateBlocked {
		t.Fatal("one yes counted for another task")
	}
	p.chain("worker", "stop", "box", "paid-two")
	// Set to stop, it waits for the first one and says so.
	id := r.must(plain(core.TierOrchestrator, core.Ephemeral))
	r.until(10*time.Second, "the task held", func() bool { return r.task(id).Held != "" })
	if second.calls.Load() != 2 || !strings.Contains(words(p.get("/board")), "set to stop") {
		t.Fatalf("%d paid calls, held: %s", second.calls.Load(), r.task(id).Held)
	}
}

// E3: the budget holds for calls made at the same time too.
func TestDailyBudgetHolds(t *testing.T) {
	r := newFresh(t)
	api := newServer(t)
	api.delay.Store(int64(300 * time.Millisecond))
	p := r.signIn()
	p.provider("Paid", api.URL, true)
	// At $100 per million out and 4096 tokens, a call can cost about 42 cents.
	p.must("/budget", "daily_usd", "1")
	p.must("/chains/worker", "on_fallback", "tell", "provider", "paid", "model", "small-model", "max_tokens", "4096", "price_in", "1", "price_out", "100")
	var ids []string
	for range 6 {
		ids = append(ids, r.must(plain(core.TierOrchestrator, core.Board)))
	}
	done := 0
	for _, id := range ids {
		if x := r.settled(id); x.State == core.StateDone {
			done++
		} else if !strings.Contains(x.Detail, "budget") {
			t.Errorf("%s %s", x.State, x.Detail)
		}
	}
	// 1000 in and 100 out cost $0.011 each.
	var usd float64
	for _, c := range r.costs() {
		usd += c.CostUSD
	}
	if want := float64(done) * 0.011; usd < want-1e-9 || usd > want+1e-9 || int(api.calls.Load()) != done {
		t.Fatalf("%d done, %d calls, $%.4f, want $%.4f", done, api.calls.Load(), usd, want)
	}
	p.must("/budget", "daily_usd", "0.05")
	if x := r.settled(r.must(plain(core.TierOrchestrator, core.Board))); x.State != core.StateBlocked || !strings.Contains(x.Detail, "budget") {
		t.Fatalf("%s %s", x.State, x.Detail)
	}
	r.until(5*time.Second, "a notice about the budget", func() bool { return strings.Contains(r.notes(), "budget") })
}

// C6, C7: a machine lent to something else is left alone, board work waits for
// it, and asking how it is never wakes it.
func TestALentMachineIsWaitedFor(t *testing.T) {
	r := newFresh(t)
	box, other := newServer(t), newServer(t)
	p := r.signIn()
	p.provider("Box", box.URL, false, "field:sleeps", "Yes", "field:status_url", box.URL+"/status", "field:status_field", "engine.mode", "field:busy_when", "gaming", "field:asleep_when", "idle")
	p.provider("Paid two", other.URL, true)
	p.must("/budget", "daily_usd", "5")
	p.chain("local", "tell", "box", "paid-two")
	r.until(20*time.Second, "the model tried", func() bool { return len(r.events(core.EvModelTried)) == 1 }) // its calls are not the task's
	listed, before := box.listed.Load(), box.calls.Load()

	box.delay.Store(int64(time.Minute))
	running := r.must(plain(core.TierHelpers, core.Board))
	r.until(10*time.Second, "a call under way", func() bool { return box.calls.Load() == before+1 })
	box.mode.Store("gaming")
	r.until(25*time.Second, "the board task held", func() bool { return r.task(running).Held != "" })
	box.delay.Store(0)
	if page := words(p.get("/board")); !strings.Contains(page, "gaming") {
		t.Fatalf("the board does not say why: %s", page)
	}
	quick := r.settled(r.must(plain(core.TierHelpers, core.Ephemeral)))
	if quick.State != core.StateDone || other.calls.Load() != 1 || !strings.Contains(r.notes(), "wo") {
		t.Fatalf("%s %s: work someone waits for goes on elsewhere", quick.State, quick.Detail)
	}
	kill9(r.daemon) // the night's work outlives a restart
	r.startReal()
	if x := r.task(running); x.Terminal() || box.calls.Load() != before+1 {
		t.Fatalf("%s, %d calls to a lent machine", x.State, box.calls.Load()-before)
	}
	box.mode.Store("ready")
	r.until(25*time.Second, "the board task done", func() bool { return r.task(running).State == core.StateDone })
	if other.calls.Load() != 1 {
		t.Fatal("board work went to the paid provider")
	}
	// Asleep, with nothing to do: only its status page is asked.
	box.mode.Store("idle")
	calls, polls := box.calls.Load(), box.polls.Load()
	time.Sleep(12 * time.Second)
	if box.calls.Load() != calls || box.listed.Load() > listed || box.polls.Load() == polls {
		t.Fatalf("calls %d->%d, lists %d->%d, polls %d->%d", calls, box.calls.Load(), listed, box.listed.Load(), polls, box.polls.Load())
	}
}

func mustJSON(v any) json.RawMessage { b, _ := json.Marshal(v); return b }

func (r *rig) costs() (rows []store.CostRow) {
	r.t.Helper()
	if err := call(r.data, "GET", "/costs", nil, &rows); err != nil {
		r.t.Fatal(err)
	}
	return rows
}

// signInWith signs in somebody the settings already know, with a new token.
func (r *rig) signInWith(name string) *person {
	r.t.Helper()
	var out struct{ Token string }
	if err := call(r.data, "POST", "/people/"+name+"/token", struct{}{}, &out); err != nil {
		r.t.Fatal(err)
	}
	jar, _ := cookiejar.New(nil)
	p := &person{r, r.webBase(), &http.Client{Jar: jar, Timeout: 20 * time.Second}}
	p.must("/login", "token", out.Token)
	return p
}
