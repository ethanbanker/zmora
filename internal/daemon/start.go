package daemon

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"zmora/internal/core"
	"zmora/internal/memory"
	"zmora/internal/model"
	"zmora/internal/webauthn"
)

// The guided first run: a page at /start/ that walks the owner of a new instance
// through claiming it, providers and models, notes, memory, approvals and a first
// task. It is off unless start.json in the data folder says on. `zmora up` turns it
// on for a data folder it makes, so an instance that was there before never sees
// it, and `zmora start off` turns it off again; what it saved stays. Every call
// goes through the same changes as the settings pages. docs/ONBOARDING.md says
// what each call does.

const (
	startPrefix     = "/start/"
	startAPI        = "/start/api/"
	startFile       = "start.json"
	startClaimLasts = 15 * time.Minute
)

// StartSteps are the steps of the page, in order. Owner and models cannot be skipped.
var StartSteps = []string{"owner", "models", "knowledge", "memory", "agents", "approvals", "first_task"}

// startShips are the files of the page. Nothing else under web/ui/onboarding is
// served: the pretend daemon and preview theme are in dev/onboarding and never built in.
var startShips = []string{"index.html", "onboarding.css", "onboarding.js", "api.js"}

// Start is start.json: whether the page is on, and how far its owner got.
type Start struct {
	On        bool                       `json:"on"`
	StartedAt string                     `json:"started_at,omitempty"`
	Finished  string                     `json:"finished,omitempty"`
	Steps     map[string]string          `json:"steps,omitempty"`
	Data      map[string]json.RawMessage `json:"data,omitempty"`
}

var startMu sync.Mutex // start.json, for every engine in this process

// ReadStart reads start.json in a data folder. Without one the page is off.
func ReadStart(dir string) (Start, error) {
	var st Start
	b, err := os.ReadFile(filepath.Join(dir, startFile))
	if errors.Is(err, fs.ErrNotExist) {
		return st, nil
	}
	if err == nil {
		err = json.Unmarshal(b, &st)
	}
	return st, err
}

// ChangeStart changes start.json in a data folder, whole or not at all.
func ChangeStart(dir string, do func(*Start) error) error {
	startMu.Lock()
	defer startMu.Unlock()
	st, err := ReadStart(dir)
	if err != nil {
		return err
	}
	if err := do(&st); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(st, "", " ")
	tmp := filepath.Join(dir, startFile+".new")
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, startFile))
}

type startClaim struct {
	name              string
	code              bool // a setup code, not the install's token
	until             time.Time
	challenge, handle []byte
}

type startState struct {
	mu     sync.Mutex
	claims map[string]*startClaim
	mux    *http.ServeMux
}

func (s *web) readStart() Start {
	st, _ := ReadStart(s.e.cfg.DataDir)
	return st
}

// passkeysHere says whether a passkey can be made for the page as it was opened.
func (s *web) passkeysHere(r *http.Request) bool { return s.here().RP != "" && s.atSite(r) }

// startRoute answers the page, its calls, and home while the page is not finished.
func (s *web) startRoute(w http.ResponseWriter, r *http.Request) bool {
	p := r.URL.Path
	if p != "/" && p != "/start" && !strings.HasPrefix(p, startPrefix) {
		return false
	}
	st := s.readStart()
	if p == "/" {
		if !st.On || st.Finished != "" || r.Method != "GET" {
			return false
		}
		if len(s.e.cfg.Settings.Config().People) > 0 {
			if me, t, ok := s.who(r); !ok || !me.Owner || s.atSite(r) && !t.strong() {
				return false
			}
		}
		http.Redirect(w, r, startPrefix, http.StatusSeeOther)
		return true
	}
	if !st.On {
		http.NotFound(w, r)
		return true
	}
	w.Header().Set("Cache-Control", "no-store")
	if p == "/start" {
		http.Redirect(w, r, startPrefix, http.StatusSeeOther)
		return true
	}
	if strings.HasPrefix(p, startAPI) {
		s.startCall(w, r)
		return true
	}
	name := cmp.Or(strings.TrimPrefix(p, startPrefix), "index.html")
	if name == "index.html" && len(s.e.cfg.Settings.Config().People) > 0 {
		// Once there is an owner, the page is theirs alone, after their passkey.
		me, t, in := s.who(r)
		switch {
		case !in:
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return true
		case s.atSite(r) && !t.strong():
			http.Redirect(w, r, "/passkey", http.StatusSeeOther)
			return true
		case !me.Owner:
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return true
		}
	}
	if r.Method != "GET" && r.Method != "HEAD" {
		http.Error(w, "not here", 405)
		return true
	}
	if name == "theme.css" {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		io.WriteString(w, startTheme)
		return true
	}
	if !slices.Contains(startShips, name) {
		http.NotFound(w, r)
		return true
	}
	b, err := uiFiles.ReadFile("web/ui/onboarding/" + name)
	if err != nil {
		http.NotFound(w, r)
		return true
	}
	ct := mime.TypeByExtension(path.Ext(name))
	if path.Ext(name) == ".js" {
		ct = "text/javascript; charset=utf-8"
	}
	w.Header().Set("Content-Type", ct)
	w.Write(b)
	return true
}

// startTheme is the theme of the other pages: their colours, fonts and light mode.
var startTheme = func() string {
	b, _ := uiFiles.ReadFile("web/ui/ui.css")
	css, _, _ := strings.Cut(string(b), "*{box-sizing")
	css = strings.ReplaceAll(css, "url(", "url(/ui/")
	return css + "\nhtml{background:var(--bg);color:var(--ink);font:15px/1.45 var(--sans)}body{margin:0}\n"
}()

type startHandler func(w http.ResponseWriter, r *http.Request, me model.Person) (any, error)

// startErr is an answer with a code of its own; its words are shown as they are.
type startErr struct {
	code int
	msg  string
}

func (e startErr) Error() string { return e.msg }

func startNo(code int, format string, args ...any) error {
	return startErr{code, fmt.Sprintf(format, args...)}
}

// Calls that work before anybody is here; all others are for an owner.
var startOpen = []string{"GET /setup/state", "POST /setup/owner/claim", "POST /setup/owner/passkey/options", "POST /setup/owner/passkey"}

func (s *web) startCall(w http.ResponseWriter, r *http.Request) {
	s.start.mu.Lock()
	if s.start.mux == nil {
		s.start.mux = s.startMux()
	}
	mux := s.start.mux
	s.start.mu.Unlock()
	if r.Method != "GET" {
		// The session cookie is SameSite=Strict already; this also stops a page of another
		// site, and a form, which cannot send JSON without asking first.
		if o := r.Header.Get("Origin"); o != "" {
			if u, err := url.Parse(o); err != nil || !strings.EqualFold(u.Host, r.Host) {
				refuse(w, 403, "This came from another site.")
				return
			}
		}
		if f := r.Header.Get("Sec-Fetch-Site"); f != "" && f != "same-origin" {
			refuse(w, 403, "This came from another site.")
			return
		}
		ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if ct != "application/json" && ct != "multipart/form-data" {
			refuse(w, 415, "Send this as JSON.")
			return
		}
	}
	mux.ServeHTTP(w, r)
}

func (s *web) startMux() *http.ServeMux {
	mux := http.NewServeMux()
	on := func(pattern string, do startHandler) {
		open := slices.Contains(startOpen, pattern)
		method, p, _ := strings.Cut(pattern, " ")
		mux.HandleFunc(method+" "+strings.TrimSuffix(startAPI, "/")+p, func(w http.ResponseWriter, r *http.Request) {
			cfg := s.e.cfg.Settings.Config()
			me, t, in := s.who(r)
			switch {
			case open && len(cfg.People) == 0:
			case !in || me.Name == "":
				refuse(w, 401, "Sign in first.")
				return
			case !me.Owner:
				refuse(w, 403, "Only the owner can change setup.")
				return
			case s.atSite(r) && !t.strong():
				refuse(w, 403, "Make your passkey first.")
				return
			}
			most := int64(256 << 10)
			if strings.HasSuffix(p, "/import") {
				most = startImportMost
			}
			r.Body = http.MaxBytesReader(w, r.Body, most)
			v, err := do(w, r, me)
			var se startErr
			switch {
			case errors.As(err, &se):
				refuse(w, se.code, se.msg)
			case err != nil:
				refuse(w, 409, uiUpper(err.Error())+".")
			case v != nil:
				reply(w, 200, v)
			}
		})
	}
	on("GET /setup/state", func(w http.ResponseWriter, r *http.Request, me model.Person) (any, error) { return s.startNow(r) })
	on("PUT /setup/steps/{step}", s.startStep)
	on("POST /setup/owner/claim", s.startClaim)
	on("POST /setup/owner/passkey/options", s.startPasskeyOptions)
	on("POST /setup/owner/passkey", s.startPasskey)
	on("GET /setup/providers/catalog", s.startCatalog)
	on("POST /setup/providers/test", s.startTestProvider)
	on("POST /setup/providers", s.startAddProvider)
	on("POST /setup/providers/signin", s.startSignIn)
	on("POST /setup/providers/signin/{id}", s.startEndSignIn)
	on("POST /setup/providers/adopt", s.startAdopt)
	on("PUT /setup/models", s.startModels)
	on("POST /setup/models/try", s.startTry)
	on("POST /setup/knowledge/check", s.startCheckFolder)
	on("POST /setup/knowledge", s.startKnowledge)
	on("POST /setup/knowledge/{id}/import", s.startImport)
	on("PUT /setup/memory", s.startMemory)
	on("GET /setup/connections/catalog", s.startConnections)
	on("POST /setup/connections/{id}/start", s.startConnection)
	on("PUT /setup/agents", s.startAgents)
	on("PUT /setup/approvals", s.startApprovals)
	on("POST /setup/first-task", s.startFirstTask)
	on("GET /tasks/{id}", s.startTask)
	on("POST /setup/finish", s.startFinish)
	return mux
}

func readJSON(r *http.Request, v any) error {
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		return startNo(400, "That could not be read. Reload the page and try again.")
	}
	return nil
}

// startNow is the state as the page reads it. Before anybody is here it holds
// nothing but the steps, so anybody may read it.
func (s *web) startNow(r *http.Request) (any, error) {
	err := ChangeStart(s.e.cfg.DataDir, func(st *Start) error {
		if st.StartedAt == "" {
			st.StartedAt = time.Now().UTC().Format(time.RFC3339)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	st, cfg := s.readStart(), s.e.cfg.Settings.Config()
	steps := map[string]string{}
	for _, x := range StartSteps {
		steps[x] = cmp.Or(st.Steps[x], "todo")
	}
	if len(cfg.People) > 0 {
		steps["owner"] = "done"
	}
	data := map[string]any{"started_at": st.StartedAt}
	if len(cfg.People) > 0 {
		for k, v := range st.Data {
			data[k] = v
		}
	}
	return map[string]any{"fresh": st.On && st.Finished == "", "steps": steps, "data": data, "passkeys": s.passkeysHere(r)}, nil
}

func (s *web) startStep(w http.ResponseWriter, r *http.Request, me model.Person) (any, error) {
	step := r.PathValue("step")
	var in struct {
		Status string          `json:"status"`
		Data   json.RawMessage `json:"data"`
	}
	if err := readJSON(r, &in); err != nil {
		return nil, err
	}
	switch {
	case !slices.Contains(StartSteps, step):
		return nil, startNo(404, "There is no such step.")
	case in.Status != "done" && in.Status != "skipped" && in.Status != "todo":
		return nil, startNo(400, "A step is done, skipped or still to do.")
	case in.Status == "skipped" && (step == "owner" || step == "models"):
		return nil, startNo(400, "This step cannot be skipped.")
	case len(in.Data) > 64<<10:
		return nil, startNo(413, "That is too much to keep for one step.")
	}
	err := ChangeStart(s.e.cfg.DataDir, func(st *Start) error {
		if st.Steps == nil {
			st.Steps, st.Data = map[string]string{}, map[string]json.RawMessage{}
		}
		st.Steps[step] = in.Status
		if len(in.Data) > 0 && string(in.Data) != "null" {
			st.Data[step] = in.Data
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.startNow(r)
}

// Owner

func (s *web) startClaim(w http.ResponseWriter, r *http.Request, _ model.Person) (any, error) {
	var in struct{ Code, Name string }
	if err := readJSON(r, &in); err != nil {
		return nil, err
	}
	if len(s.e.cfg.Settings.Config().People) > 0 {
		return nil, startNo(409, "This Zmora has an owner already.")
	}
	if s.e.closedOnly() != nil {
		return nil, startNo(409, "This site is open to the internet, so a setup code does not work here. On the machine Zmora runs on, run zmora claim and open the link it gives.")
	}
	if s.tries.limited(remote(r)) {
		w.Header().Set("Retry-After", "60")
		return nil, startNo(429, "There were too many wrong setup codes from this device. Wait a minute, then try again.")
	}
	coded, isCode := s.e.codes.use(in.Code)
	if !(isCode && coded == nobody) && !(s.token != "" && same(tokenHash(strings.TrimSpace(in.Code)), tokenHash(s.token))) {
		s.tries.failed(remote(r))
		return nil, startNo(403, "That setup code is wrong or has expired. Run zmora code on the machine Zmora runs on for a new one.")
	}
	name, err := s.newName(in.Name)
	if err != nil {
		return nil, err
	}
	token := webauthn.B64.EncodeToString(random(32))
	s.start.mu.Lock()
	if s.start.claims == nil {
		s.start.claims = map[string]*startClaim{}
	}
	for k, c := range s.start.claims {
		if time.Now().After(c.until) {
			delete(s.start.claims, k)
		}
	}
	s.start.claims[token] = &startClaim{name: name, code: isCode, until: time.Now().Add(startClaimLasts)}
	s.start.mu.Unlock()
	return map[string]any{"claim_token": token, "passkey": s.passkeysHere(r)}, nil
}

func (s *web) claimOf(token string) (*startClaim, error) {
	s.start.mu.Lock()
	defer s.start.mu.Unlock()
	c := s.start.claims[token]
	if c == nil || time.Now().After(c.until) {
		return nil, startNo(409, "That took too long. Enter the setup code again; run zmora code for a new one.")
	}
	return c, nil
}

func (s *web) startPasskeyOptions(w http.ResponseWriter, r *http.Request, _ model.Person) (any, error) {
	var in struct {
		ClaimToken string `json:"claim_token"`
	}
	if err := readJSON(r, &in); err != nil {
		return nil, err
	}
	c, err := s.claimOf(in.ClaimToken)
	if err != nil {
		return nil, err
	}
	if !s.passkeysHere(r) {
		return nil, startNo(409, "Passkeys work only at this Zmora's site address.")
	}
	s.start.mu.Lock()
	c.challenge, c.handle = random(32), random(16)
	q, h := c.challenge, c.handle
	s.start.mu.Unlock()
	var algs []map[string]any
	for _, a := range webauthn.Algorithms {
		algs = append(algs, map[string]any{"type": "public-key", "alg": a})
	}
	return map[string]any{"publicKey": map[string]any{
		"challenge": webauthn.B64.EncodeToString(q), "rp": map[string]string{"id": s.here().RP, "name": s.app},
		"user":             map[string]string{"id": webauthn.B64.EncodeToString(h), "name": c.name, "displayName": c.name},
		"pubKeyCredParams": algs, "timeout": 300000, "attestation": "none", "excludeCredentials": []any{},
		"authenticatorSelection": map[string]any{"residentKey": "required", "requireResidentKey": true, "userVerification": "required"},
	}}, nil
}

func (s *web) startPasskey(w http.ResponseWriter, r *http.Request, _ model.Person) (any, error) {
	var in struct {
		ClaimToken string `json:"claim_token"`
		Credential *struct {
			Response struct {
				ClientDataJSON    string `json:"clientDataJSON"`
				AttestationObject string `json:"attestationObject"`
			} `json:"response"`
		} `json:"credential"`
	}
	if err := readJSON(r, &in); err != nil {
		return nil, err
	}
	c, err := s.claimOf(in.ClaimToken)
	if err != nil {
		return nil, err
	}
	withKey := s.passkeysHere(r)
	var k webauthn.Key
	switch {
	case withKey && (in.Credential == nil || c.challenge == nil):
		return nil, startNo(400, "Make the passkey first.")
	case withKey:
		dec := func(v string) []byte { b, _ := webauthn.B64.DecodeString(strings.TrimRight(v, "=")); return b }
		if k, err = webauthn.Register(dec(in.Credential.Response.ClientDataJSON), dec(in.Credential.Response.AttestationObject), c.challenge, s.here()); err != nil {
			return nil, startNo(403, "That passkey could not be checked: %s.", err)
		}
	case in.Credential != nil:
		return nil, startNo(400, "Passkeys work only at this Zmora's site address.")
	}
	s.start.mu.Lock()
	delete(s.start.claims, in.ClaimToken) // the claim works once, whatever happens next
	s.start.mu.Unlock()
	codes, err := s.firstOwner(c, withKey, k, deviceName(r.UserAgent()))
	if err != nil {
		return nil, err
	}
	p, _ := s.e.cfg.Settings.Config().Person(c.name)
	how := map[bool]string{true: "code", false: "token"}[c.code]
	if withKey {
		how = byPasskey
	}
	if err := s.noteAccount(r, p.Name, p.Name, p.Name+" claimed this Zmora as its owner, on the setup page", false); err != nil {
		return nil, err
	}
	if err := s.e.memoryByDefault(p.Name); err != nil {
		return nil, err
	}
	if err := s.enter(w, r, p, how); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "codes": codes}, nil
}

// firstOwner makes the first person, an owner, with their passkey if there is one:
// both or neither.
func (s *web) firstOwner(c *startClaim, withKey bool, k webauthn.Key, label string) (codes []string, err error) {
	set, made, now := s.e.cfg.Settings, false, time.Now()
	err = s.e.access.update(func(a *accounts) error {
		err := set.Update(func(cfg *model.Config) error {
			if len(cfg.People) > 0 {
				return startNo(409, "This Zmora has an owner already.")
			}
			cfg.People = append(cfg.People, model.Person{Name: c.name, Owner: true})
			return nil
		}, nil)
		if made = err == nil; err != nil || !withKey {
			return err
		}
		a.Accounts = slices.DeleteFunc(a.Accounts, func(x Account) bool { return x.Person == c.name })
		a.of(c.name).Handle = c.handle
		if err := a.addPasskey(c.name, s.here().RP, label, k, now); err != nil {
			return err
		}
		codes = a.newCodes(c.name)
		return nil
	})
	if err != nil && made {
		set.Update(func(cfg *model.Config) error {
			cfg.People = slices.DeleteFunc(cfg.People, func(p model.Person) bool { return p.Name == c.name })
			return nil
		}, nil)
	}
	return codes, err
}

// Providers and models

func (s *web) startCatalog(w http.ResponseWriter, r *http.Request, me model.Person) (any, error) {
	kinds := []map[string]any{}
	found := localServers(r.Context())
	for _, k := range model.Kinds {
		if !startKind(k) {
			continue
		}
		kinds = append(kinds, map[string]any{"id": k.ID, "label": k.Name, "needs_url": k.Local, "needs_key": k.Key == "required" || k.Key == "optional", "default_url": k.URL, "advanced": advancedKind(k)})
	}
	return map[string]any{"kinds": kinds, "found": found, "signin": s.startSubscription(r.Context())}, nil
}

// startKind: a kind the setup page lists with an address or a key. A subscription
// is signed in to instead; see startSubscription.
func startKind(k model.Kind) bool { return k.Speaks == "openai" || k.Speaks == "anthropic" }

// advancedKind: an API billed by use where a subscription to the same models can
// be signed in to. It is offered after the others, as the less usual way.
func advancedKind(k model.Kind) bool { return k.Speaks == "anthropic" }

// startSubscription is what the setup page offers for a subscription sign-in:
// whether one can be made here, and the ones on this machine nobody added yet.
func (s *web) startSubscription(ctx context.Context) map[string]any {
	k, _ := model.KindOf(claudeCode)
	out := map[string]any{"kind": k.ID, "label": k.Name, "available": s.canSignIn(), "found": []map[string]string{}}
	if !s.canSignIn() {
		out["missing"] = "Claude Code is not installed on this machine, so a subscription cannot be signed in to here. Run the installer again to add it, or connect a provider below."
		return out
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	found := []map[string]string{}
	for _, f := range s.finds(ctx, s.e.cfg.Settings.Config()) {
		found = append(found, map[string]string{"dir": f.ID, "account": f.Account})
	}
	out["found"] = found
	return out
}

func (s *web) startSignIn(w http.ResponseWriter, r *http.Request, me model.Person) (any, error) {
	id, link, err := s.beginSignIn(me.Name)
	if err != nil {
		return nil, err
	}
	return map[string]string{"id": id, "url": link}, nil
}

func (s *web) startEndSignIn(w http.ResponseWriter, r *http.Request, me model.Person) (any, error) {
	var in struct{ Code string }
	if err := readJSON(r, &in); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	p, err := s.endSignIn(ctx, me.Name, r.PathValue("id"), in.Code)
	if err != nil {
		return map[string]any{"ok": false, "error": sentence(err.Error())}, nil
	}
	return s.startAdded(ctx, p), nil
}

func (s *web) startAdopt(w http.ResponseWriter, r *http.Request, me model.Person) (any, error) {
	var in struct{ Dir string }
	if err := readJSON(r, &in); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	p, err := s.adoptSignIn(ctx, me, in.Dir)
	if err != nil {
		return map[string]any{"ok": false, "error": sentence(err.Error())}, nil
	}
	return s.startAdded(ctx, p), nil
}

// startAdded checks a subscription just added and lists its models.
func (s *web) startAdded(ctx context.Context, p model.Provider) map[string]any {
	t := s.e.testProvider(ctx, p.ID)
	list := []model.ModelInfo{}
	for _, m := range s.e.cfg.Settings.Statuses() {
		if m.ID == p.ID {
			list = m.Models
		}
	}
	if k, _ := model.KindOf(p.Kind); len(list) == 0 {
		for _, m := range k.Models { // what it takes when it does not say
			list = append(list, model.ModelInfo{ID: m, Name: uiUpper(m)})
		}
	}
	return map[string]any{"ok": true, "id": p.ID, "label": p.Name, "kind": p.Kind, "account": p.Account, "tested": t.OK, "detail": t.Detail, "models": startModelList(p, list)}
}

// startPorts are where model servers usually answer on the machine they run on.
var startPorts = []int{11434, 1234, 8080, 8000, 5000}

// localServers are model servers that answer on this machine's own loopback.
func localServers(ctx context.Context) []map[string]string {
	ctx, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
	defer cancel()
	var mu sync.Mutex
	var wg sync.WaitGroup
	found := map[int]bool{}
	for _, port := range startPorts {
		wg.Go(func() {
			u := "http://" + net.JoinHostPort("127.0.0.1", strconv.Itoa(port)) + "/v1/models"
			req, _ := http.NewRequestWithContext(ctx, "GET", u, nil)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				return
			}
			defer resp.Body.Close()
			var v struct {
				Data []json.RawMessage `json:"data"`
			}
			if resp.StatusCode == 200 && json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&v) == nil && v.Data != nil {
				mu.Lock()
				found[port] = true
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	out := []map[string]string{}
	for _, port := range startPorts {
		if found[port] {
			out = append(out, map[string]string{"kind": "local", "label": fmt.Sprintf("Model server on port %d", port), "url": fmt.Sprintf("http://127.0.0.1:%d/v1", port)})
		}
	}
	return out
}

type startProvider struct {
	Kind, URL, Key, Label string
}

// providerForm is the settings form for a provider the page describes.
func providerForm(in startProvider) (url.Values, model.Kind, error) {
	k, ok := model.KindOf(in.Kind)
	if !ok || !startKind(k) {
		return nil, k, startNo(400, "Pick a provider from the list.")
	}
	f := url.Values{"kind": {k.ID}, "field:name": {cmp.Or(strings.TrimSpace(in.Label), k.Name)}, "field:slots": {strconv.Itoa(core.DefaultExecutionConcurrency)}}
	if k.Local {
		f.Set("field:url", strings.TrimSpace(in.URL))
	}
	if k.Billing == "" { // says nothing of its price: it is treated as paid, which needs prices and a budget
		f.Set("field:billing", byUse)
	}
	if in.Key != "" {
		f.Set("field:key", in.Key)
	}
	return f, k, nil
}

func (s *web) startTestProvider(w http.ResponseWriter, r *http.Request, me model.Person) (any, error) {
	var in startProvider
	if err := readJSON(r, &in); err != nil {
		return nil, err
	}
	f, k, err := providerForm(in)
	if err != nil {
		return nil, err
	}
	p := model.Provider{Kind: k.ID, Owner: me.Name}
	key, _, problems := fill(k, &p, f, claudeHome())
	if len(problems) > 0 {
		return map[string]any{"ok": false, "error": firstProblem(problems)}, nil
	}
	if k.Key == "required" && key == "" {
		return map[string]any{"ok": false, "error": "It needs a key."}, nil
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	list, err := s.e.cfg.Settings.Discover(ctx, p, key)
	if err != nil {
		return map[string]any{"ok": false, "error": uiUpper(err.Error()) + "."}, nil
	}
	return map[string]any{"ok": true, "models": startModelList(p, list)}, nil
}

func startModelList(p model.Provider, list []model.ModelInfo) []map[string]any {
	out := []map[string]any{}
	for _, m := range list {
		if m.Use != "" { // embeddings and the like
			continue
		}
		x := map[string]any{"id": m.ID, "label": cmp.Or(m.Name, m.ID), "local": p.Bills() == model.Free, "plan": p.Bills() == model.Subscription, "ctx": m.Context}
		if m.PriceIn != nil && m.PriceOut != nil {
			x["price_in"], x["price_out"] = *m.PriceIn, *m.PriceOut
		}
		out = append(out, x)
	}
	return out
}

func firstProblem(problems map[string]string) string {
	for _, f := range []string{"name", "url", "key", "billing", "slots"} {
		if p := problems[f]; p != "" {
			return p
		}
	}
	for _, p := range problems {
		return p
	}
	return ""
}

func (s *web) startAddProvider(w http.ResponseWriter, r *http.Request, me model.Person) (any, error) {
	var in startProvider
	if err := readJSON(r, &in); err != nil {
		return nil, err
	}
	f, k, err := providerForm(in)
	if err != nil {
		return nil, err
	}
	p, problems, err := s.e.saveProvider(me, model.Provider{Kind: k.ID, Owner: me.Name}, f)
	if err != nil {
		return nil, err
	}
	if len(problems) > 0 {
		return nil, startNo(400, "%s", firstProblem(problems))
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	s.e.cfg.Settings.Check(ctx, p.ID) // so that its models are known when the chain is saved
	return map[string]string{"id": p.ID}, nil
}

// startModelOf finds the provider of a model the page names, newest provider first.
// The page may also name it as provider|model.
func (s *web) startModelOf(me model.Person, id string) (provider, name string, err error) {
	if p, m, ok := strings.Cut(id, quickSep); ok {
		if x, there := s.e.cfg.Settings.Config().Provider(p); there && x.Owner == me.Name {
			return p, m, nil
		}
	}
	st := s.e.model.Statuses()
	for i := len(st) - 1; i >= 0; i-- {
		if st[i].Owner != me.Name {
			continue
		}
		if _, ok := model.FindModel(st[i].Models, id); ok {
			return st[i].ID, id, nil
		}
	}
	// A subscription that did not list its models takes the names its kind takes.
	cfg := s.e.cfg.Settings.Config()
	for i := len(cfg.Providers) - 1; i >= 0; i-- {
		p := cfg.Providers[i]
		if k, _ := model.KindOf(p.Kind); p.Owner == me.Name && slices.Contains(k.Models, id) {
			return p.ID, id, nil
		}
	}
	return "", "", startNo(400, "The model %s is not on any provider added here. Test and add its provider first.", id)
}

// samePlan are a person's other sign-ins of the subscription kind of provider id.
func (s *web) samePlan(me model.Person, id string) (out []string) {
	cfg := s.e.cfg.Settings.Config()
	x, ok := cfg.Provider(id)
	if !ok || x.Kind != claudeCode {
		return nil
	}
	for _, p := range cfg.Providers {
		if p.ID != id && p.Kind == x.Kind && p.Owner == me.Name {
			out = append(out, p.ID)
		}
	}
	return out
}

// startChain saves the model and its fallbacks for most work and for planning.
func (s *web) startChain(me model.Person, ids []string) error {
	v := url.Values{}
	var had []string
	for _, id := range ids {
		p, m, err := s.startModelOf(me, id)
		if err != nil {
			return err
		}
		if slices.Contains(had, p+quickSep+m) {
			continue
		}
		had = append(had, p+quickSep+m)
		v.Add("provider", p)
		v.Add("model", m)
		// Every account of a subscription signed in to takes the same model in turn,
		// so that work goes on when one reaches its limit.
		for _, o := range s.samePlan(me, p) {
			if !slices.Contains(had, o+quickSep+m) {
				had = append(had, o+quickSep+m)
				v.Add("provider", o)
				v.Add("model", m)
			}
		}
	}
	for _, tier := range []string{core.TierWorker, core.TierOrchestrator} {
		if _, err := s.e.saveChain(me, tier, v); err != nil {
			return err
		}
	}
	return nil
}

type startCaps struct {
	TaskUSD  *float64 `json:"task_usd"`
	DayUSD   *float64 `json:"day_usd"`
	MonthUSD *float64 `json:"month_usd"`
	WarnPct  *float64 `json:"warn_pct"`
}

// startSpend saves what a task and a day may cost. Nothing given leaves it as it is.
func (s *web) startSpend(me model.Person, c startCaps) error {
	for _, x := range []*float64{c.TaskUSD, c.DayUSD} {
		if x != nil && (*x < 0 || *x > 1000) {
			return startNo(400, "A limit is an amount from 0 to 1000 dollars.")
		}
	}
	if c.TaskUSD != nil && *c.TaskUSD > 0 {
		err := s.e.saveSettings(me.Name, nil, func(cfg *model.Config) error {
			cfg.TaskBudget.MaxCostUSD = *c.TaskUSD
			return nil
		}, "set what a task may cost to %s dollars", strconv.FormatFloat(*c.TaskUSD, 'f', -1, 64))
		if err != nil {
			return err
		}
	}
	if c.DayUSD != nil {
		return s.e.setBudget(me, strconv.FormatFloat(*c.DayUSD, 'f', -1, 64))
	}
	return nil
}

func (s *web) startModels(w http.ResponseWriter, r *http.Request, me model.Person) (any, error) {
	var in struct {
		Main      string    `json:"main"`
		Fallbacks []string  `json:"fallbacks"`
		Caps      startCaps `json:"caps"`
	}
	if err := readJSON(r, &in); err != nil {
		return nil, err
	}
	if in.Main == "" {
		return nil, startNo(400, "Pick a main model.")
	}
	if err := s.startChain(me, append([]string{in.Main}, in.Fallbacks...)); err != nil {
		return nil, err
	}
	if err := s.startSpend(me, in.Caps); err != nil {
		return nil, err
	}
	return map[string]bool{"ok": true}, nil
}

const startHello = "This is a test from the setup page. Finish this task at once, without reading or changing any file: as its summary, say hello and what kind of work you can help with, in one or two short sentences."

func (s *web) startTry(w http.ResponseWriter, r *http.Request, me model.Person) (any, error) {
	var in struct{ Model string }
	if err := readJSON(r, &in); err != nil {
		return nil, err
	}
	p, m, err := s.startModelOf(me, in.Model)
	if err != nil {
		return nil, err
	}
	first := s.e.cfg.Settings.Config().Chain(me.Name, core.TierWorker).Steps
	if len(first) == 0 || first[0].Provider != p || first[0].Model != m {
		if err := s.startChain(me, []string{p + quickSep + m}); err != nil {
			return nil, err
		}
		first = s.e.cfg.Settings.Config().Chain(me.Name, core.TierWorker).Steps
	}
	sp := core.Normalize(core.Spec{Goal: startHello, Tier: core.TierWorker, Lifetime: core.Ephemeral, Scope: []string{"."}, Output: core.ReadOnly, Capabilities: []string{"read"}})
	t := core.Task{ID: "t_setup_hello", Profile: me.Name, State: core.StateRunning, Tier: core.TierWorker, Spec: sp, Steps: []core.Step{{N: 1, Attempts: 1, Open: true}}}
	ch, err := s.e.pick(t, core.TierWorker, 0, first[0])
	if err != nil {
		return map[string]any{"ok": false, "error": uiUpper(err.Error()) + "."}, nil
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	req := core.ModelRequested{Step: 1, Attempt: 1, Tier: core.TierWorker, Model: ch.Model, Plan: ch.Plan}
	var rep model.Reply
	var ms int64
	usd := 0.0
	t0 := time.Now()
	for range 2 { // a reply that cannot be read is asked for again, as in real work
		t1 := time.Now()
		rep, err = s.e.model.Call(ctx, t, req)
		rep.Usage.LatencyMS = time.Since(t1).Milliseconds()
		if uerr := s.e.used(me.Name, req, rep.Usage, "a test message from the setup page", err); uerr != nil {
			return nil, uerr
		}
		usd += rep.Usage.CostUSD
		if err != nil || rep.Action.Kind != core.ActInvalid {
			break
		}
	}
	ms = time.Since(t0).Milliseconds()
	rep.Usage.CostUSD = usd
	if err != nil {
		return map[string]any{"ok": false, "error": uiUpper(err.Error()) + ".", "ms": ms, "usd": rep.Usage.CostUSD}, nil
	}
	text := rep.Action.Summary
	switch rep.Action.Kind {
	case core.ActComplete:
	case core.ActTool:
		text = "It answered, and wanted to start work with " + rep.Action.Tool + "."
	case core.ActInvalid:
		return map[string]any{"ok": false, "error": "It answered, but in a form Zmora cannot read. Pick another model.", "ms": ms, "usd": rep.Usage.CostUSD}, nil
	default:
		text = cmp.Or(rep.Action.Reason, rep.Action.Summary, "It answered.")
	}
	return map[string]any{"ok": true, "reply": Visible(short(text, 600)), "ms": ms, "usd": rep.Usage.CostUSD}, nil
}

// Knowledge and memory

const (
	startImportMost = 100 << 20 // bytes in one upload
	startFileMost   = 25 << 20
	startFilesMost  = 200
)

func cleanFolder(p string) (string, error) {
	p = strings.TrimSpace(p)
	if !filepath.IsAbs(p) {
		return "", startNo(400, "Give the whole path, starting with /.")
	}
	p = filepath.Clean(p)
	fi, err := os.Stat(p)
	if err != nil || !fi.IsDir() {
		return "", startNo(400, "There is no folder at %s on the machine Zmora runs on.", p)
	}
	return p, nil
}

func (s *web) startCheckFolder(w http.ResponseWriter, r *http.Request, me model.Person) (any, error) {
	var in struct{ Path string }
	if err := readJSON(r, &in); err != nil {
		return nil, err
	}
	p, err := cleanFolder(in.Path)
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error()}, nil
	}
	files, size, stop := 0, int64(0), time.Now().Add(3*time.Second)
	filepath.WalkDir(p, func(x string, d fs.DirEntry, err error) error {
		if err != nil || time.Now().After(stop) || files >= 100000 {
			return filepath.SkipDir
		}
		if strings.HasPrefix(d.Name(), ".") && x != p {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type().IsRegular() {
			if fi, err := d.Info(); err == nil {
				files, size = files+1, size+fi.Size()
			}
		}
		return nil
	})
	return map[string]any{"ok": true, "files": files, "bytes": size}, nil
}

// setNotes makes a folder the person's notes, as the people page does.
func (s *web) setNotes(me model.Person, dir string) error {
	o, err := memory.OpenNotes(memory.NoteScope{Root: dir, Include: []string{"."}})
	if err != nil {
		return err
	}
	o.Close()
	return s.e.saveSettings(me.Name, nil, func(c *model.Config) error {
		i := slices.IndexFunc(c.People, func(p model.Person) bool { return p.Name == me.Name })
		if i < 0 {
			return errors.New("there is nobody by that name")
		}
		c.People = slices.Clone(c.People)
		c.People[i].Notes = &model.Notes{Folder: dir}
		return nil
	}, "changed the notes folder of %s, on the setup page", me.Name)
}

func (s *web) madeNotes(id string) string { return filepath.Join(s.e.cfg.DataDir, "notes", id) }

func (s *web) startKnowledge(w http.ResponseWriter, r *http.Request, me model.Person) (any, error) {
	var in struct{ Mode, Name, Path string }
	if err := readJSON(r, &in); err != nil {
		return nil, err
	}
	switch in.Mode {
	case "path":
		p, err := cleanFolder(in.Path)
		if err != nil {
			return nil, err
		}
		return map[string]string{"id": "linked"}, s.setNotes(me, p)
	case "create":
		id := slug(cmp.Or(in.Name, "notes"))
		if id == "" || id == "linked" {
			id = "notes"
		}
		dir := s.madeNotes(id)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
		return map[string]string{"id": id}, s.setNotes(me, dir)
	}
	return nil, startNo(400, "Link a folder or make a new one.")
}

// startImport puts files into a notes folder the page made. A folder that was
// linked stays as it was: it is only read.
func (s *web) startImport(w http.ResponseWriter, r *http.Request, me model.Person) (any, error) {
	id := r.PathValue("id")
	dir := s.madeNotes(id)
	if slug(id) != id || me.Notes == nil || me.Notes.Folder != dir {
		return nil, startNo(400, "Files can only be added to a knowledge base made here. A linked folder is only read.")
	}
	mr, err := r.MultipartReader()
	if err != nil {
		return nil, startNo(400, "Send the files as a form.")
	}
	n := 0
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, startNo(413, "The files are too big together; send fewer at once.")
		}
		name := filepath.Base(strings.ReplaceAll(part.FileName(), "\\", "/"))
		if part.FormName() != "files" || name == "." || name == "/" || strings.HasPrefix(name, ".") {
			part.Close()
			continue
		}
		if n >= startFilesMost {
			return nil, startNo(413, "At most %d files at once.", startFilesMost)
		}
		f, err := os.OpenFile(filepath.Join(dir, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, fs.ErrExist) {
			ext := filepath.Ext(name)
			f, err = os.CreateTemp(dir, strings.TrimSuffix(name, ext)+"-*"+ext)
		}
		if err != nil {
			return nil, err
		}
		wrote, err := io.Copy(f, io.LimitReader(part, startFileMost+1))
		f.Close()
		if err != nil || wrote > startFileMost {
			os.Remove(f.Name())
			return nil, startNo(413, "%s is bigger than 25 MB.", name)
		}
		n++
	}
	return map[string]int{"files": n}, nil
}

var replyStyles = map[string]string{"short": "Keep replies short.", "balanced": "Keep replies to the point, with detail where it helps.", "detailed": "Give detailed replies."}

func (s *web) startMemory(w http.ResponseWriter, r *http.Request, me model.Person) (any, error) {
	var in struct {
		CallMe     string `json:"call_me"`
		About      string `json:"about"`
		ReplyStyle string `json:"reply_style"`
	}
	if err := readJSON(r, &in); err != nil {
		return nil, err
	}
	var lines []string
	if v := strings.TrimSpace(in.CallMe); v != "" {
		lines = append(lines, "Call me "+v+".")
	}
	if v := strings.TrimSpace(in.About); v != "" {
		lines = append(lines, "About me: "+v)
	}
	if v := replyStyles[in.ReplyStyle]; v != "" {
		lines = append(lines, v)
	}
	persona := strings.Join(lines, "\n")
	if len(persona) > model.MaxPersona {
		return nil, startNo(400, "That is too long; keep it under %d characters.", model.MaxPersona-100)
	}
	return map[string]bool{"ok": true}, s.e.saveSettings(me.Name, nil, func(c *model.Config) error {
		i := slices.IndexFunc(c.People, func(p model.Person) bool { return p.Name == me.Name })
		if i < 0 {
			return errors.New("there is nobody by that name")
		}
		c.People = slices.Clone(c.People)
		c.People[i].Persona = persona
		return nil
	}, "changed how they want to be worked for, on the setup page")
}

// Connections, agents, approvals

func (s *web) startConnections(w http.ResponseWriter, r *http.Request, me model.Person) (any, error) {
	out := []map[string]any{}
	for _, k := range model.ConnectKinds {
		if k.Local {
			continue
		}
		on := slices.ContainsFunc(me.Accounts, func(c model.Connection) bool { return c.Kind == k.ID })
		out = append(out, map[string]any{"id": k.ID, "label": k.Name, "about": k.Where + " Then add it under Settings, Connections.", "connected": on})
	}
	return map[string]any{"connections": out}, nil
}

func (s *web) startConnection(w http.ResponseWriter, r *http.Request, me model.Person) (any, error) {
	k, ok := model.ConnectKindOf(r.PathValue("id"))
	if !ok || !strings.HasPrefix(k.Get, "https://") {
		return nil, startNo(404, "There is no such connection here.")
	}
	return map[string]string{"url": k.Get}, nil
}

// startAgents keeps the names the page shows. Every task here runs on the models
// chosen for its kind of work, so a name changes nothing else.
func (s *web) startAgents(w http.ResponseWriter, r *http.Request, me model.Person) (any, error) {
	var in struct {
		Agents []struct{ Name, Role, Model string } `json:"agents"`
	}
	if err := readJSON(r, &in); err != nil {
		return nil, err
	}
	if len(in.Agents) == 0 || len(in.Agents) > 10 {
		return nil, startNo(400, "Keep one to ten agents.")
	}
	for _, a := range in.Agents {
		if n := strings.TrimSpace(a.Name); n == "" || len(n) > 40 {
			return nil, startNo(400, "Every agent needs a name of up to 40 characters.")
		}
	}
	return map[string]bool{"ok": true}, nil
}

func (s *web) startApprovals(w http.ResponseWriter, r *http.Request, me model.Person) (any, error) {
	var in struct {
		Ask     map[string]bool `json:"ask"`
		Budgets startCaps       `json:"budgets"`
	}
	if err := readJSON(r, &in); err != nil {
		return nil, err
	}
	// Sending, spending, deleting, pushing and installing always wait for a yes here;
	// only running commands in the task's own folder can go without one.
	shell, given := in.Ask["shell"]
	if !given {
		shell = true
	}
	err := s.e.saveSettings(me.Name, nil, func(c *model.Config) error {
		a := map[string]string{}
		for k, v := range c.Approvals {
			a[k] = v
		}
		if delete(a, core.ClassWork); shell {
			a[core.ClassWork] = "ask"
		}
		c.Approvals = a
		return nil
	}, "set whether running commands asks first: %v, on the setup page", shell)
	if err != nil {
		return nil, err
	}
	if err := s.startSpend(me, in.Budgets); err != nil {
		return nil, err
	}
	return map[string]bool{"ok": true}, nil
}

// First task

func (s *web) startFirstTask(w http.ResponseWriter, r *http.Request, me model.Person) (any, error) {
	var in struct{ Agent, Text string }
	if err := readJSON(r, &in); err != nil {
		return nil, err
	}
	id, err := s.e.Say(r.Context(), me.Name, "", "", in.Text, May{})
	if err != nil {
		return nil, err
	}
	return map[string]string{"task_id": id}, nil
}

func (s *web) startTask(w http.ResponseWriter, r *http.Request, me model.Person) (any, error) {
	t, ok := s.e.Task(r.PathValue("id"))
	if !ok || t.Profile != me.Name {
		return nil, startNo(404, "There is no such task of yours.")
	}
	status := map[string]string{core.StateQueued: "working", core.StateRunning: "working", core.StateDone: "done",
		core.StateWaiting: "needs_person", core.StateBlocked: "needs_answer", core.StateFailed: "failed", core.StateKilled: "stopped"}[t.State]
	summary := t.Detail
	if t.Result != nil {
		summary = t.Result.Summary
	}
	out := map[string]any{"status": cmp.Or(status, "working"), "summary": Visible(short(summary, 4000)), "cost_usd": t.Usage.CostUSD + t.ChildCost}
	if blocked := s.e.blockedOn(t); blocked != "" {
		out["status"], out["blocked_on"] = "needs_person", blocked
	}
	return out, nil
}

func (s *web) startFinish(w http.ResponseWriter, r *http.Request, me model.Person) (any, error) {
	err := ChangeStart(s.e.cfg.DataDir, func(st *Start) error {
		st.Finished = time.Now().UTC().Format(time.RFC3339)
		return nil
	})
	if err != nil {
		return nil, err
	}
	// Memory starts with what setup did, the first task too, instead of waiting for the night.
	for _, sc := range s.e.Schedules(me.Name) {
		if sc.Kind == core.RunsMemory && sc.Enabled {
			if err := s.e.RunNow(me.Name, sc.ID); err != nil {
				log.Printf("zmora daemon: the first memory reading for %s did not start: %v", me.Name, err)
			}
			break
		}
	}
	return map[string]string{"home": "/"}, s.e.noteChange(me.Name, "finished the setup page")
}

// MemoryNightly is the schedule a new owner gets: without one, nothing that was
// done is ever read into memory.
const MemoryNightly = "Memory, each night"

// memoryByDefault gives somebody the nightly memory schedule, unless they have one.
func (e *Engine) memoryByDefault(profile string) error {
	for _, s := range e.Schedules(profile) {
		if s.Kind == core.RunsMemory {
			return nil
		}
	}
	_, err := e.SaveSchedule(profile, core.Schedule{Name: MemoryNightly, Cron: "30 3 * * *", Kind: core.RunsMemory, Enabled: true})
	return err
}
