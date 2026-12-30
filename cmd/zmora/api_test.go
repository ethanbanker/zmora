package main

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"zmora/internal/core"
	"zmora/internal/daemon"
	"zmora/internal/fake"
)

// The API on the web port: a program with a key acts as one person, and can do
// less than they can.

var keyRE = regexp.MustCompile(`zk_[A-Za-z0-9_-]{43}`)

// program uses the API with a key.
type program struct {
	r         *rig
	base, key string
}

// send does one request and returns the status and the body.
func (g *program) send(method, path string, in any, header ...string) (int, string) {
	g.r.t.Helper()
	var body io.Reader
	switch v := in.(type) {
	case nil:
	case string:
		body = strings.NewReader(v)
	default:
		body = strings.NewReader(string(mustJSON(v)))
	}
	req, _ := http.NewRequest(method, g.base+path, body)
	if g.key != "" {
		req.Header.Set("Authorization", "Bearer "+g.key)
	}
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	resp, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		g.r.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// must expects code and reads the answer into out.
func (g *program) must(code int, method, path string, in, out any) string {
	g.r.t.Helper()
	got, b := g.send(method, path, in)
	if got != code {
		g.r.t.Fatalf("%s %s: %d, want %d: %s", method, path, got, code, b)
	}
	if out != nil {
		if err := json.Unmarshal([]byte(b), out); err != nil {
			g.r.t.Fatalf("%s %s: %v: %s", method, path, err, b)
		}
	}
	return b
}

// newKey makes a key on the People page, where it is shown once.
func (p *person) newKey(name string) *program {
	p.r.t.Helper()
	page := p.must("/keys", "name", name)
	key := keyRE.FindString(page)
	if key == "" {
		p.r.t.Fatalf("no key shown: %s", words(page))
	}
	if strings.Contains(p.get("/people"), key) {
		p.r.t.Fatal("the key is shown again")
	}
	return &program{p.r, p.base, key}
}

func TestHealthz(t *testing.T) {
	r := newPhase2(t)
	g := &program{r: r, base: r.webBase()}
	if code, b := g.send("GET", "/healthz", nil); code != 200 || b != `{"status":"ok"}`+"\n" {
		t.Fatalf("%d %s", code, b)
	}
	kill9(r.hand)
	if code, b := g.send("GET", "/healthz", nil); code != 503 || strings.Contains(b, "ok") {
		t.Fatalf("%d %s", code, b)
	}
}

func TestAKeyActsAsItsPersonAndNoMore(t *testing.T) {
	r, ada, ben := twoPeople(t)
	nightly, bens := ada.newKey("nightly"), ben.newKey("script of ben")
	if _, page := ada.post("/keys", map[string][]string{"name": {"Nightly"}}); !strings.Contains(words(page), "already") {
		t.Fatal("two keys of one person have the same name")
	}

	// Only a hash is kept, readable by this user alone, and nowhere else.
	fi, err := os.Stat(r.data + "/api-keys.json")
	file, _ := os.ReadFile(r.data + "/api-keys.json")
	h := sha256.Sum256([]byte(nightly.key))
	if err != nil || fi.Mode().Perm() != 0o600 || !strings.Contains(string(file), hex.EncodeToString(h[:])) {
		t.Fatalf("%v %v %s", err, fi.Mode(), file)
	}

	// It starts a task as its person, and the task says so.
	var x daemon.APITask
	nightly.must(201, "POST", "/api/v1/tasks", brief(fake.Script{Turns: []fake.Turn{finish()}}), &x)
	if x.Profile != "ada" || x.ByKey != "nightly" || x.ID == "" {
		t.Fatalf("%+v", x)
	}
	done := r.settled(x.ID)
	nightly.must(200, "GET", "/api/v1/tasks/"+x.ID, nil, &x)
	if x.State != core.StateDone || x.Result == nil || done.Spec.ByKey != "nightly" {
		t.Fatalf("%+v", x)
	}
	var evs struct{ Events []core.Event }
	nightly.must(200, "GET", "/api/v1/tasks/"+x.ID+"/events", nil, &evs)
	if len(evs.Events) < 3 || evs.Events[0].Type != core.EvTaskCreated {
		t.Fatalf("%+v", evs)
	}
	last := evs.Events[len(evs.Events)-1].Seq
	nightly.must(200, "GET", "/api/v1/tasks/"+x.ID+"/events?after="+itoa(int(last)), nil, &evs)
	if len(evs.Events) != 0 {
		t.Fatalf("after the last one: %+v", evs)
	}

	// Somebody else's task does not exist, as far as ben's key can tell.
	_, none := bens.send("GET", "/api/v1/tasks/t_000000000000", nil)
	for _, path := range []string{"/api/v1/tasks/" + x.ID, "/api/v1/tasks/" + x.ID + "/events"} {
		if code, b := bens.send("GET", path, nil); code != 404 || b != none {
			t.Errorf("%s: %d %s, want %s", path, code, b, none)
		}
	}
	if code, b := bens.send("POST", "/api/v1/tasks/"+x.ID+"/stop", nil); code != 404 || b != none {
		t.Errorf("ben's key stops ada's task: %d %s", code, b)
	}
	var page struct{ Tasks []daemon.APITask }
	bens.must(200, "GET", "/api/v1/tasks", nil, &page)
	if len(page.Tasks) != 0 {
		t.Fatalf("ben's key lists %+v", page.Tasks)
	}
	// An owner sees everyone's, as on the web pages.
	theirs := r.as("ben", brief(fake.Script{Turns: []fake.Turn{finish()}}))
	nightly.must(200, "GET", "/api/v1/tasks/"+theirs, nil, nil)

	// A key cannot say yes, no or anything else that needs a person.
	wait := nightly.must(201, "POST", "/api/v1/tasks", asks(tricky), &x)
	a := r.waiting(x.ID)
	for _, path := range []string{"decide", "approve", "deny", "resolve", "edit", "answer", "adjust", "kill", "resume"} {
		d := map[string]string{"call_id": a.CallID, "decision": core.Approve, "shown": a.Hash, "by": "ada"}
		if code, b := nightly.send("POST", "/api/v1/tasks/"+x.ID+"/"+path, d); code != 404 {
			t.Errorf("%s: %d %s", path, code, b)
		}
	}
	for _, path := range []string{"/api/v1/resume", "/api/v1/halt", "/api/v1/settings", "/api/v1/people", "/api/v1/keys", "/api/v1/providers", "/api/v1/budget"} {
		if code, b := nightly.send("POST", path, map[string]string{"by": "ada"}); code != 404 {
			t.Errorf("%s: %d %s", path, code, b)
		}
	}
	if code, _ := nightly.send("PUT", "/api/v1/tasks/"+x.ID, wait); code != 404 {
		t.Error("PUT on a task", code)
	}
	if got := r.task(x.ID); got.State != core.StateWaiting || len(r.sent("send_message")) != 0 {
		t.Fatalf("%s, sent %d", got.State, len(r.sent("send_message")))
	}

	// The key is only for the API, the cookie only for the pages.
	if code, b := ada.send("GET", "/api/v1/tasks"); code != 401 {
		t.Errorf("a cookie opened the API: %d %s", code, b)
	}
	for _, path := range []string{"/", "/tasks/" + x.ID, "/people"} {
		if code, b := nightly.send("GET", path, nil); code != 403 || strings.Contains(b, "nightly") {
			t.Errorf("a key opened %s: %d %s", path, code, words(b))
		}
		if code, _ := ada.send("GET", path, "Authorization", "Bearer "+nightly.key); code != 403 {
			t.Errorf("%s took a key beside the cookie: %d", path, code)
		}
	}
	if code, _ := nightly.send("POST", "/api/v1/tasks/"+x.ID+"/stop", nil, "Origin", "http://elsewhere.example"); code != 403 {
		t.Error("a request from another site was taken", code)
	}

	// A person sees where it came from, also after a restart, because the log says so.
	kill9(r.daemon)
	r.startDaemon()
	r.waitUp()
	ada.base = r.webBase()
	ben.base, nightly.base, bens.base = ada.base, ada.base, ada.base
	if page := words(ada.get("/tasks/" + x.ID)); !strings.Contains(page, "Started by key nightly") {
		t.Fatalf("not said on the task: %s", page)
	}
	if page := words(ada.get("/people")); !strings.Contains(page, "nightly") || !strings.Contains(page, "Last used") || !strings.Contains(page, "script of ben") {
		t.Fatalf("keys not listed: %s", page)
	}
	if page := ben.get("/people"); strings.Contains(page, "nightly") {
		t.Fatal("ben sees ada's keys")
	}

	// It may stop its person's work.
	nightly.must(200, "POST", "/api/v1/tasks/"+x.ID+"/stop", map[string]string{"reason": "not needed"}, &x)
	if x.State != core.StateKilled || !strings.Contains(x.Detail, "with the key nightly: not needed") {
		t.Fatalf("%+v", x)
	}
	nightly.must(409, "POST", "/api/v1/tasks/"+x.ID+"/stop", nil, nil)
	if len(r.sent("send_message")) != 0 {
		t.Fatal("sent after all")
	}

	// The key itself is nowhere but in the program's hands.
	b, err := daemon.Backup(r.data, r.dir()+"/backup.tgz")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{r.data + "/config.json", r.data + "/keys.json", r.data + "/zmora.db", r.dir() + "/log", r.data + "/api-keys.json"} {
		if got, _ := os.ReadFile(f); strings.Contains(string(got), nightly.key) || strings.Contains(string(got), bens.key) {
			t.Errorf("a key is in %s", f)
		}
	}
	for name, text := range unpacked(t, b) {
		if name == "api-keys.json" || strings.Contains(text, nightly.key) || strings.Contains(text, hex.EncodeToString(h[:])) {
			t.Errorf("the backup has %s with a key or its hash", name)
		}
	}

	// Removed means it no longer works; so does removing its person.
	ids := keyIDs(ada.get("/people")) // newest first: ben's, then nightly
	if len(ids) != 2 || len(keyIDs(ben.get("/people"))) != 1 {
		t.Fatalf("an owner sees %d keys", len(ids))
	}
	if code, _ := ben.post("/keys/"+ids[1]+"/remove", nil); code < 400 {
		t.Fatal("ben removed a key of ada's")
	}
	nightly.must(200, "GET", "/api/v1/tasks", nil, nil)
	ada.must("/keys/" + ids[1] + "/remove")
	if code, _ := nightly.send("GET", "/api/v1/tasks", nil); code != 401 {
		t.Fatal("a removed key works", code)
	}
	bens.must(200, "GET", "/api/v1/tasks", nil, nil)
	ada.must("/people/ben/remove")
	if code, _ := bens.send("GET", "/api/v1/tasks", nil); code != 401 {
		t.Fatal("the key of a removed person works", code)
	}
	if file, _ := os.ReadFile(r.data + "/api-keys.json"); strings.Contains(string(file), `"ben"`) {
		t.Fatalf("kept: %s", file)
	}
}

func keyIDs(page string) (out []string) {
	for _, m := range regexp.MustCompile(`/keys/([0-9a-f]{16})/remove`).FindAllStringSubmatch(page, -1) {
		out = append(out, m[1])
	}
	return out
}

// unpacked reads a backup into memory, by name.
func unpacked(t *testing.T, file string) map[string]string {
	f, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	tr := tar.NewReader(z)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(tr)
		out[h.Name] = string(b)
	}
}

func TestTheAPIHasLimits(t *testing.T) {
	r := newPhase2(t)
	ada := r.signIn()
	g := ada.newKey("busy")
	if code, b := (&program{r, g.base, ""}).send("GET", "/api/v1/tasks", nil); code != 401 || !strings.Contains(b, `"error"`) {
		t.Fatalf("no key: %d %s", code, b)
	}

	// Bodies and pages.
	if code, b := g.send("POST", "/api/v1/tasks", `{"brief":"`+strings.Repeat("x", 4<<20)+`"}`); code != 413 {
		t.Errorf("a large body: %d %.200s", code, b)
	}
	forged := mustJSON(brief(fake.Script{Turns: []fake.Turn{finish()}}))
	forged = append(forged[:len(forged)-1], []byte(`,"by_key":"someone else"}`)...)
	if code, b := g.send("POST", "/api/v1/tasks", string(forged)); code != 400 || !strings.Contains(b, "by_key") {
		t.Errorf("a brief chose its own key: %d %s", code, b)
	}
	if err := call(r.data, "POST", "/tasks", daemon.CreateRequest{Profile: "ada", Spec: forged}, nil); err == nil {
		t.Error("a brief on the socket chose its key")
	}
	var made []string
	for range 5 {
		var x daemon.APITask
		g.must(201, "POST", "/api/v1/tasks", brief(fake.Script{Turns: []fake.Turn{finish()}}), &x)
		made = append(made, x.ID)
	}
	var seen []string // of those, in the order given; the harness may have its own
	cursor, twice := "", map[string]bool{}
	for range 10 {
		var page struct {
			Tasks []daemon.APITask
			Next  string
		}
		g.must(200, "GET", "/api/v1/tasks?limit=2&cursor="+cursor, nil, &page)
		for _, x := range page.Tasks {
			if twice[x.ID] {
				t.Fatalf("%s on two pages", x.ID)
			}
			if twice[x.ID] = true; strings.Contains(strings.Join(made, " "), x.ID) {
				seen = append(seen, x.ID)
			}
		}
		if cursor = page.Next; cursor == "" {
			break
		}
	}
	for i := range made {
		if len(seen) != len(made) || seen[i] != made[len(made)-1-i] {
			t.Fatalf("pages %v, made %v", seen, made)
		}
	}
	for _, q := range []string{"limit=0", "limit=201", "limit=x", "cursor=nope"} {
		g.must(400, "GET", "/api/v1/tasks?"+q, nil, nil)
	}
	g.must(400, "GET", "/api/v1/tasks/"+made[0]+"/events?after=x", nil, nil)

	// Sixty tasks a minute, good briefs or bad: seven were asked for above.
	for range 60 - 7 {
		g.must(400, "POST", "/api/v1/tasks", map[string]string{"goal": "no brief"}, nil)
	}
	if code, b := g.send("POST", "/api/v1/tasks", brief(fake.Script{Turns: []fake.Turn{finish()}})); code != 429 || !strings.Contains(b, "60") {
		t.Fatalf("the 61st: %d %s", code, b)
	}
	g.must(200, "GET", "/api/v1/tasks?limit=1", nil, nil) // reading goes on

	// Wrong keys from one address: after ten, the right one waits too.
	wrong := &program{r, g.base, "zk_" + strings.Repeat("A", 43)}
	for range 10 {
		wrong.must(401, "GET", "/api/v1/tasks", nil, nil)
	}
	wrong.must(429, "GET", "/api/v1/tasks", nil, nil)
	if code, b := g.send("GET", "/api/v1/tasks", nil); code != 429 || strings.Contains(b, g.key) {
		t.Fatalf("%d %s", code, b)
	}
	// The sign-in page is not touched by it.
	if page := ada.get("/"); !strings.Contains(page, "</html>") {
		t.Fatal(words(page))
	}
}

// A provider that refuses is not asked again, nor another in its place: a
// person decides, and may try again.
func TestAProviderRefusalGoesToAPerson(t *testing.T) {
	r := newFresh(t)
	first, second := newServer(t), newServer(t)
	p := r.signIn()
	p.provider("Box", first.URL, false)
	p.provider("Paid two", second.URL, true)
	p.must("/budget", "daily_usd", "5")
	p.chain("worker", "tell", "box", "paid-two")
	p.chain("deep", "tell", "paid-two")
	first.refuse.Store(true)
	before := first.calls.Load()
	x := r.settled(r.must(plain(core.TierOrchestrator, core.Board)))
	if x.State != core.StateBlocked || x.Reason != core.ReasonProvider || x.Detail != "I cannot help with that." {
		t.Fatalf("%s %s %q", x.State, x.Reason, x.Detail)
	}
	if first.calls.Load() == before || second.calls.Load() != 0 || x.Tier != core.TierOrchestrator || x.Escalations != 0 ||
		len(x.Steps) != 1 || x.Steps[0].Attempts != 1 || x.Steps[0].Errors != 0 {
		t.Fatalf("%d and %d calls, at %s, %d escalations, steps %+v", first.calls.Load()-before, second.calls.Load(), x.Tier, x.Escalations, x.Steps)
	}
	if r.count("", core.EvFallback) != 0 {
		t.Fatal("it fell back")
	}
	page := words(p.get("/tasks/" + x.ID))
	if !strings.Contains(page, "The provider refused to answer") || !strings.Contains(page, "I cannot help with that.") {
		t.Fatal(page)
	}
	first.refuse.Store(false)
	p.must("/tasks/"+x.ID+"/resolve", "decision", "retry")
	if x = r.settled(x.ID); x.State != core.StateDone || second.calls.Load() != 0 {
		t.Fatalf("%s %s", x.State, x.Detail)
	}
}

func (p *person) send(method, path string, header ...string) (int, string) {
	p.r.t.Helper()
	req, _ := http.NewRequest(method, p.base+path, nil)
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	return p.do(req)
}
