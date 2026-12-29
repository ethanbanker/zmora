package main

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"zmora/internal/core"
	"zmora/internal/webauthn"
	"zmora/internal/webauthn/softkey"
)

// The guided first run at /start/, as its page uses it.

var setupCode = regexp.MustCompile(`[A-Z2-9]{4}-[A-Z2-9]{4}`)

// call sends JSON to the page's calls, as api.js does.
func (p *person) call(method, path string, body any) (int, map[string]any) {
	p.r.t.Helper()
	var rd *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	} else {
		rd = bytes.NewReader(nil)
	}
	req, _ := http.NewRequest(method, p.base+"/start/api"+path, rd)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if method != "GET" {
		req.Header.Set("Origin", p.base)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
	}
	code, b := p.do(req)
	var x map[string]any
	if json.Unmarshal([]byte(b), &x) != nil {
		x = map[string]any{"error": b}
	}
	return code, x
}

func (p *person) callOK(method, path string, body any) map[string]any {
	p.r.t.Helper()
	code, x := p.call(method, path, body)
	if code != 200 {
		p.r.t.Fatalf("%s %s: %d %v", method, path, code, x)
	}
	return x
}

func noRedirects(p *person) *person {
	c := *p.c
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &person{p.r, p.base, &c}
}

func (p *person) goesTo(path string) string {
	p.r.t.Helper()
	req, _ := http.NewRequest("GET", p.base+path, nil)
	resp, err := noRedirects(p).c.Do(req)
	if err != nil {
		p.r.t.Fatal(err)
	}
	resp.Body.Close()
	return resp.Header.Get("Location")
}

func TestTheSetupPageIsOffUnlessTurnedOn(t *testing.T) {
	r := newFresh(t)
	jar, _ := cookiejar.New(nil)
	p := &person{r, r.webBase(), &http.Client{Jar: jar, Timeout: 20 * time.Second}}
	if code, _ := p.page("/start/"); code != 404 {
		t.Fatalf("the setup page answers while it is off: %d", code)
	}
	if to := p.goesTo("/"); strings.HasPrefix(to, "/start") {
		t.Fatalf("home goes to the setup page while it is off: %s", to)
	}
	if out := r.cliOK("start"); !strings.Contains(out, "off") {
		t.Fatal(out)
	}
	r.cliOK("start", "on")
	if to := p.goesTo("/"); to != "/start/" {
		t.Fatalf("home goes to %q, not the setup page", to)
	}
	r.cliOK("start", "off")
	if code, _ := p.page("/start/api/setup/state"); code != 404 {
		t.Fatalf("its calls answer once it is off: %d", code)
	}
}

func TestOnlyANewDataFolderGetsTheSetupPage(t *testing.T) {
	d := t.TempDir()
	if !newData(d) {
		t.Fatal("an empty folder is not new")
	}
	os.WriteFile(filepath.Join(d, "zmora.db"), nil, 0o600)
	if newData(d) {
		t.Fatal("a folder with data in it is new")
	}
}

func TestTheSetupPageShipsNoStandIns(t *testing.T) {
	r := newFresh(t)
	r.cliOK("start", "on")
	jar, _ := cookiejar.New(nil)
	p := &person{r, r.webBase(), &http.Client{Jar: jar, Timeout: 20 * time.Second}}
	for path, want := range map[string]int{"/start/": 200, "/start/onboarding.js": 200, "/start/api.js": 200, "/start/onboarding.css": 200, "/start/theme.css": 200,
		"/start/mock.js": 404, "/start/preview-theme.css": 404, "/start/check.py": 404, "/start/CONTRACT.md": 404, "/start/../ui/ui.css": 404} {
		if code, _ := p.page(path); code != want {
			t.Errorf("%s: %d, want %d", path, code, want)
		}
	}
	if b := p.get("/start/onboarding.js"); strings.Contains(b, "mock") {
		t.Error("the page still loads the stand-in daemon")
	}
}

// A stranger installs it on their own network, where passkeys cannot work, and
// goes through every step with a model server of their own.
func TestAStrangerIsWalkedThroughSetup(t *testing.T) {
	r := newFresh(t)
	box := newServer(t)
	r.cliOK("start", "on")
	jar, _ := cookiejar.New(nil)
	p := &person{r, r.webBase(), &http.Client{Jar: jar, Timeout: 30 * time.Second}}
	if to := p.goesTo("/"); to != "/start/" {
		t.Fatalf("home goes to %q", to)
	}
	st := p.callOK("GET", "/setup/state", nil)
	if st["fresh"] != true || st["passkeys"] != false || st["steps"].(map[string]any)["owner"] != "todo" {
		t.Fatalf("state: %v", st)
	}
	// Nothing but the owner's steps before there is an owner.
	if code, _ := p.call("GET", "/setup/providers/catalog", nil); code != 401 {
		t.Fatalf("the catalog without an owner: %d", code)
	}
	if code, x := p.call("POST", "/setup/owner/claim", map[string]string{"code": "AAAA-BBBB", "name": "Mara"}); code != 403 {
		t.Fatalf("a wrong code: %d %v", code, x)
	}
	// Another site cannot press the buttons.
	req, _ := http.NewRequest("POST", p.base+"/start/api/setup/owner/claim", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://evil.example")
	if code, _ := p.do(req); code != 403 {
		t.Fatalf("a request of another site: %d", code)
	}
	code := setupCode.FindString(r.cliOK("code"))
	claim := p.callOK("POST", "/setup/owner/claim", map[string]string{"code": code, "name": "Mara"})
	if claim["passkey"] != false {
		t.Fatalf("passkeys offered where none can work: %v", claim)
	}
	// The code works more than once in its 15 minutes, as at /login, but only one claim makes an owner.
	jar3, _ := cookiejar.New(nil)
	eve := &person{r, p.base, &http.Client{Jar: jar3, Timeout: 20 * time.Second}}
	evesClaim := eve.callOK("POST", "/setup/owner/claim", map[string]string{"code": code, "name": "Eve"})
	p.callOK("POST", "/setup/owner/passkey", map[string]any{"claim_token": claim["claim_token"], "credential": nil})
	if code, x := eve.call("POST", "/setup/owner/passkey", map[string]any{"claim_token": evesClaim["claim_token"], "credential": nil}); code != 401 {
		t.Fatalf("a second owner: %d %v", code, x)
	}
	if code, _ := eve.call("GET", "/setup/providers/catalog", nil); code != 401 {
		t.Fatal("the second claim signed in")
	}
	if code, _ := p.call("POST", "/setup/owner/passkey", map[string]any{"claim_token": claim["claim_token"], "credential": nil}); code != 409 {
		t.Fatal("a claim worked twice")
	}
	if got := r.people(); len(got) != 1 || got[0] != "mara owner" {
		t.Fatalf("people: %v", got)
	}
	// Without a schedule nothing done is ever read into memory, so the owner gets one.
	var ss []core.Schedule
	call(r.data, "GET", "/schedules", nil, &ss)
	if len(ss) != 1 || ss[0].Kind != core.RunsMemory || !ss[0].Enabled || ss[0].Cron == "" {
		t.Fatalf("schedules of a new owner: %+v", ss)
	}
	p.callOK("PUT", "/setup/steps/owner", map[string]any{"status": "done", "data": map[string]string{"name": "Mara"}})
	if code, _ := p.call("PUT", "/setup/steps/models", map[string]any{"status": "skipped"}); code != 400 {
		t.Fatal("the models step was skipped")
	}

	// Providers and models.
	cat := p.callOK("GET", "/setup/providers/catalog", nil)
	if len(cat["kinds"].([]any)) == 0 {
		t.Fatalf("no kinds: %v", cat)
	}
	bad := p.callOK("POST", "/setup/providers/test", map[string]string{"kind": "local", "url": "http://127.0.0.1:1/v1", "label": "Nothing"})
	if bad["ok"] != false || bad["error"] == "" {
		t.Fatalf("a wrong address: %v", bad)
	}
	prov := map[string]string{"kind": "local", "url": box.URL + "/v1", "label": "My box"}
	tested := p.callOK("POST", "/setup/providers/test", prov)
	if tested["ok"] != true || len(tested["models"].([]any)) != 2 {
		t.Fatalf("testing the box: %v", tested)
	}
	if _, err := os.Stat(r.data + "/config.json"); err == nil {
		if b, _ := os.ReadFile(r.data + "/config.json"); strings.Contains(string(b), "My box") {
			t.Fatal("testing saved the provider")
		}
	}
	added := p.callOK("POST", "/setup/providers", prov)
	if added["id"] != "my-box" {
		t.Fatalf("added: %v", added)
	}
	if code, x := p.call("PUT", "/setup/models", map[string]any{"main": "no-such-model"}); code != 400 {
		t.Fatalf("a model nobody has: %d %v", code, x)
	}
	try := p.callOK("POST", "/setup/models/try", map[string]string{"model": "small-model"})
	if try["ok"] != true || try["reply"] != "done" {
		t.Fatalf("the test message: %v", try)
	}
	p.callOK("PUT", "/setup/models", map[string]any{"main": "small-model", "fallbacks": []string{"large-model"}, "caps": map[string]any{"task_usd": 2, "day_usd": 5}})
	cfg, _ := os.ReadFile(r.data + "/config.json")
	for _, want := range []string{`"large-model"`, `"max_cost_usd": 2`} {
		if !strings.Contains(string(cfg), want) {
			t.Errorf("the settings lack %s", want)
		}
	}

	// Knowledge: a folder that is only read, then one made here with files in it.
	notes := t.TempDir()
	os.WriteFile(notes+"/a.md", []byte("# A\nhello"), 0o600)
	if x := p.callOK("POST", "/setup/knowledge/check", map[string]string{"path": notes}); x["ok"] != true || x["files"] != 1.0 {
		t.Fatalf("checking a folder: %v", x)
	}
	if x := p.callOK("POST", "/setup/knowledge/check", map[string]string{"path": "relative/path"}); x["ok"] != false {
		t.Fatalf("a relative path: %v", x)
	}
	p.callOK("POST", "/setup/knowledge", map[string]string{"mode": "path", "path": notes})
	if code, _ := p.upload("linked", "b.md", "x"); code != 400 {
		t.Fatal("files were put into a linked folder")
	}
	made := p.callOK("POST", "/setup/knowledge", map[string]string{"mode": "create", "name": "My notes"})
	if made["id"] != "my-notes" {
		t.Fatalf("made: %v", made)
	}
	if code, b := p.upload("my-notes", "../../escape.md", "# Escape"); code != 200 || !strings.Contains(b, `"files":1`) {
		t.Fatalf("uploading: %d %s", code, b)
	}
	if _, err := os.Stat(r.data + "/notes/my-notes/escape.md"); err != nil {
		t.Fatal("the upload is not in its folder")
	}

	p.callOK("PUT", "/setup/memory", map[string]string{"call_me": "Mara", "about": "I run a small bakery.", "reply_style": "short"})
	cfg, _ = os.ReadFile(r.data + "/config.json")
	if !strings.Contains(string(cfg), "I run a small bakery.") {
		t.Error("what Mara said about herself is not kept")
	}
	if x := p.callOK("GET", "/setup/connections/catalog", nil); len(x["connections"].([]any)) == 0 {
		t.Errorf("no connections: %v", x)
	}
	if code, _ := p.call("POST", "/setup/connections/nope/start", map[string]any{}); code != 404 {
		t.Error("a connection that is not there started")
	}
	p.callOK("PUT", "/setup/agents", map[string]any{"agents": []map[string]string{{"name": "Assistant", "role": "helps"}}})
	p.callOK("PUT", "/setup/approvals", map[string]any{"ask": map[string]bool{"shell": true, "spend": false}, "budgets": map[string]any{"task_usd": 1, "day_usd": 3}})
	cfg, _ = os.ReadFile(r.data + "/config.json")
	if !strings.Contains(string(cfg), `"work": "ask"`) {
		t.Errorf("running commands does not ask: %s", cfg)
	}

	task := p.callOK("POST", "/setup/first-task", map[string]string{"agent": "Assistant", "text": "Tell me what you can do with this setup"})
	id, _ := task["task_id"].(string)
	r.until(15*time.Second, "the first task done", func() bool {
		x := p.callOK("GET", "/tasks/"+id, nil)
		return x["status"] == "done"
	})
	p.callOK("PUT", "/setup/steps/first_task", map[string]any{"status": "done"})
	if x := p.callOK("POST", "/setup/finish", map[string]any{}); x["home"] != "/" {
		t.Fatalf("finish: %v", x)
	}
	if to := p.goesTo("/"); strings.HasPrefix(to, "/start") {
		t.Fatal("home still goes to the setup page")
	}
	var ts []core.Task
	call(r.data, "GET", "/tasks", nil, &ts)
	if len(ts) == 0 || ts[0].Profile != "mara" {
		t.Fatalf("tasks: %v", ts)
	}
	// Finishing reads what setup did into memory at once, not at night.
	var ran core.ScheduleRan
	r.until(15*time.Second, "the first memory reading", func() bool {
		for _, e := range r.events(core.EvScheduleRan) {
			if json.Unmarshal(e.Payload, &ran) == nil && ran.ID == ss[0].ID {
				return true
			}
		}
		return false
	})
	// The stand-in model fails the reading trial, which says why; nothing to read would be wrong.
	if ran.TaskID == "" && (ran.Skipped == "" || strings.Contains(ran.Skipped, "nothing new")) {
		t.Fatalf("finishing setup read nothing into memory: %+v", ran)
	}

	// Somebody else on the network gets nothing of it.
	jar2, _ := cookiejar.New(nil)
	other := &person{r, p.base, &http.Client{Jar: jar2, Timeout: 20 * time.Second}}
	if code, _ := other.call("POST", "/setup/owner/claim", map[string]string{"code": "AAAA-BBBB", "name": "Eve"}); code != 409 && code != 401 {
		t.Fatalf("a claim after the owner: %d", code)
	}
	if code, _ := other.call("GET", "/setup/state", nil); code != 401 {
		t.Fatal("a stranger reads the setup")
	}
	if to := other.goesTo("/start/"); to != "/login" {
		t.Fatalf("the page sends a stranger to %q", to)
	}
}

func (p *person) upload(id, name, body string) (int, string) {
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	f, _ := w.CreateFormFile("files", name)
	f.Write([]byte(body))
	w.Close()
	req, _ := http.NewRequest("POST", p.base+"/start/api/setup/knowledge/"+id+"/import", &b)
	req.Header.Set("Content-Type", w.FormDataContentType())
	req.Header.Set("Origin", p.base)
	return p.do(req)
}

// At the site's address the owner makes a passkey and gets recovery codes.
func TestTheOwnerClaimsASiteWithAPasskey(t *testing.T) {
	r := newFresh(t)
	f := r.front()
	r.cliOK("site", "https://"+siteName)
	r.cliOK("start", "on")
	ada := f.visitor("10.0.0.5")
	st := ada.callOK("GET", "/setup/state", nil)
	if st["passkeys"] != true {
		t.Fatalf("no passkeys at the site: %v", st)
	}
	claim := ada.callOK("POST", "/setup/owner/claim", map[string]string{"code": setupCode.FindString(r.cliOK("code")), "name": "Ada"})
	if code, _ := ada.call("POST", "/setup/owner/passkey", map[string]any{"claim_token": claim["claim_token"], "credential": nil}); code != 400 {
		t.Fatal("an owner was made without a passkey where one works")
	}
	opts := ada.callOK("POST", "/setup/owner/passkey/options", map[string]any{"claim_token": claim["claim_token"]})["publicKey"].(map[string]any)
	if opts["rp"].(map[string]any)["id"] != siteName {
		t.Fatalf("options: %v", opts)
	}
	k := softkey.New(-7)
	e := webauthn.B64.EncodeToString
	cred := map[string]any{"id": e(k.ID), "type": "public-key", "response": map[string]string{
		"clientDataJSON": e(softkey.Client("webauthn.create", challengeOf(opts), ada.base)), "attestationObject": e(k.Create(siteName))}}
	done := ada.callOK("POST", "/setup/owner/passkey", map[string]any{"claim_token": claim["claim_token"], "credential": cred})
	if codes, _ := done["codes"].([]any); len(codes) == 0 {
		t.Fatalf("no recovery codes: %v", done)
	}
	if !ada.in() {
		t.Fatal("the passkey did not sign Ada in")
	}
	ada.callOK("GET", "/setup/providers/catalog", nil)
	// Her passkey gets her in again from another browser.
	again := f.visitor("10.0.0.5")
	if code, x := again.taps(k); code != 200 || !again.in() {
		t.Fatalf("signing in again: %d %v", code, x)
	}
}

func TestAnOpenSiteTakesNoSetupCode(t *testing.T) {
	r := newFresh(t)
	f := r.front()
	r.cliOK("site", "https://"+siteName, "--open")
	r.cliOK("start", "on")
	x := f.visitor("203.0.113.5")
	if code, out := x.call("POST", "/setup/owner/claim", map[string]string{"code": webToken(r), "name": "Mallory"}); code != 409 || !strings.Contains(out["error"].(string), "zmora claim") {
		t.Fatalf("a token on an open site: %d %v", code, out)
	}
	if len(r.people()) != 0 {
		t.Fatal("somebody got in")
	}
}

// A real install has the helper, so an owner's first chat gets a card to put Zmora on
// the web. Setup's own first task must not: the setup page shows no cards, and setup
// would never finish. The first chat after setup asks instead.
func TestSetupsFirstTaskIsNotHeldByACard(t *testing.T) {
	r := newRig(t)
	sock := r.dir() + "/host.sock"
	newFakeHost(t, sock)
	r.startReal("ZMORA_HOST_SOCK="+sock, "ZMORA_HOST_TEST=1")
	box := newServer(t)
	r.cliOK("start", "on")
	jar, _ := cookiejar.New(nil)
	p := &person{r, r.webBase(), &http.Client{Jar: jar, Timeout: 30 * time.Second}}
	claim := p.callOK("POST", "/setup/owner/claim", map[string]string{"code": setupCode.FindString(r.cliOK("code")), "name": "Mara"})
	p.callOK("POST", "/setup/owner/passkey", map[string]any{"claim_token": claim["claim_token"], "credential": nil})
	p.callOK("POST", "/setup/providers", map[string]string{"kind": "local", "url": box.URL + "/v1", "label": "My box"})
	p.callOK("PUT", "/setup/models", map[string]any{"main": "small-model"})
	task := p.callOK("POST", "/setup/first-task", map[string]string{"agent": "Assistant", "text": "Tell me what you can do with this setup"})
	id, _ := task["task_id"].(string)
	r.until(15*time.Second, "the first task done, with no card", func() bool {
		return p.callOK("GET", "/tasks/"+id, nil)["status"] == "done"
	})
	p.callOK("POST", "/setup/finish", map[string]any{})
	// After setup, the first chat gets the card.
	x := p.said(nil, turnsJSON(answer("Hi.")))
	cardOf(r, p, x.ID, x.ID, "needs a web address first")
}
