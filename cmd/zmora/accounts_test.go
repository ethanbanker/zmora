package main

import (
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"zmora/internal/core"
	"zmora/internal/fake"
)

const accountTestKey = "tok-8f41c2e97ab35d60"

// outsider stands in for somebody's API and writes down what reached it.
type outsider struct {
	*httptest.Server
	mu  sync.Mutex
	got []string
}

func newOutsider(t *testing.T) *outsider {
	s := &outsider{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+accountTestKey {
			http.Error(w, "who are you", 401)
			return
		}
		b, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.got = append(s.got, r.Method+" "+r.URL.String()+" "+string(b))
		s.mu.Unlock()
		io.WriteString(w, `{"title":"Fix the gate","seen":"`+r.Header.Get("Authorization")+`"}`)
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *outsider) calls() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(s.got, "\n")
}

func (p *person) connects(s *outsider, kv ...string) (int, string) {
	v := url.Values{"name": {"Shop"}, "base": {s.URL + "/v1"}, "key": {accountTestKey}, "test": {"/me"}, "local": {"1"}}
	for i := 0; i < len(kv); i += 2 {
		v.Set(kv[i], kv[i+1])
	}
	return p.post("/accounts", v)
}

// keyIn lists the files of an install that hold the key.
func keyIn(dir string) (out []string) {
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if b, _ := os.ReadFile(p); strings.Contains(string(b), accountTestKey) {
				out = append(out, filepath.Base(p))
			}
		}
		return nil
	})
	return out
}

func accountTask(caps []string, turns ...fake.Turn) core.Spec {
	sp := brief(fake.Script{Turns: append(turns, finish())})
	sp.Capabilities = append([]string{core.ClassRead, core.ClassWork}, caps...)
	return sp
}

func TestAnAccountIsUsedWithoutShowingItsKey(t *testing.T) {
	r, s := newPhase2(t), newOutsider(t)
	p := r.signIn()
	if code, page := p.connects(s, "key", "tok-wrong-wrong"); code != 409 || !strings.Contains(page, "does not take this key") || strings.Contains(page, "tok-wrong") {
		t.Fatalf("a wrong key: %d %s", code, words(page))
	}
	if code, page := p.connects(s, "send", "1"); code != 200 || !strings.Contains(page, "asks you before each change") || strings.Contains(page, accountTestKey) {
		t.Fatalf("%d %s", code, words(page))
	}
	id := r.must(accountTask([]string{core.CapAccounts, core.ClassExternalWrite},
		use("shop_read", map[string]string{"path": "/orders?open=1"}),
		use("shop_send", map[string]string{"method": "POST", "path": "/orders", "body": `{"n":2}`})))
	r.until(20e9, "the change is asked about", func() bool { return r.task(id).State == core.StateWaiting })
	if got := s.calls(); strings.Contains(got, "POST") || !strings.Contains(got, "GET /v1/orders?open=1") {
		t.Fatalf("before the yes the service saw:\n%s", got)
	}
	host := strings.TrimPrefix(s.URL, "http://")
	if page := words(p.get("/tasks/" + id)); !strings.Contains(page, "Change something at "+host+"/v1?") {
		t.Errorf("the question does not say where it goes: %s", page)
	}
	f := p.form(id)
	f.Set("decision", "approve")
	if code, page := p.post("/tasks/"+id+"/decide", f); code != 200 {
		t.Fatalf("%d %s", code, words(page))
	}
	if x := r.settled(id); x.State != core.StateDone {
		t.Fatalf("%s %s %s", x.State, x.Reason, x.Detail)
	}
	if got := s.calls(); strings.Count(got, `POST /v1/orders {"n":2}`) != 1 {
		t.Errorf("the service saw:\n%s", got)
	}
	out := r.task(id).Steps[0].Call.Result.Output
	if !strings.Contains(out, "Fix the gate") || !strings.Contains(out, "[key hidden]") {
		t.Errorf("the task was told: %s", out)
	}
	for _, f := range keyIn(r.dir()) {
		if f != "keys.json" {
			t.Errorf("the key is in %s", f)
		}
	}
	if len(keyIn(r.dir())) == 0 {
		t.Error("the key was not found where it is kept, so this proves nothing")
	}

	// Taken away, it is gone at once, and so is the key.
	p.must("/accounts/shop/remove")
	if left := keyIn(r.dir()); len(left) > 0 {
		t.Errorf("after removing it the key is still in %v", left)
	}
}

func TestAnAccountIsOnlyForTasksThatMayUseIt(t *testing.T) {
	r, s := newPhase2(t), newOutsider(t)
	p := r.signIn()
	if code, page := p.connects(s); code != 200 { // to read only
		t.Fatalf("%d %s", code, words(page))
	}
	before := s.calls()
	read := use("shop_read", map[string]string{"path": "/orders"})
	r.settled(r.must(accountTask([]string{core.ClassExternalRead}, read)))
	r.settled(r.must(accountTask([]string{core.CapAccounts, core.ClassExternalWrite}, use("shop_send", map[string]string{"method": "POST", "path": "/orders"}))))
	if got := s.calls(); got != before {
		t.Errorf("a task without the right reached the service:\n%s", got)
	}

	// The account is removed while a change waits for its yes: the yes comes too late.
	p.must("/accounts/shop/send", "send", "1")
	id := r.must(accountTask([]string{core.CapAccounts, core.ClassExternalWrite}, use("shop_send", map[string]string{"method": "DELETE", "path": "/orders/7"})))
	r.until(20e9, "the change is asked about", func() bool { return r.task(id).State == core.StateWaiting })
	f := p.form(id)
	p.must("/accounts/shop/remove")
	f.Set("decision", "approve")
	p.post("/tasks/"+id+"/decide", f)
	x := r.settled(id)
	if out := x.Steps[0].Call.Result; out == nil || !strings.Contains(out.Output, "not connected any more") {
		t.Errorf("%s: %+v", x.State, out)
	}
	if got := s.calls(); got != before {
		t.Errorf("it was used after it was removed:\n%s", got)
	}
}

// What a task read with a key must not leave in an address nobody gave it, also when the
// rules do not ask about addresses.
func TestAfterAnAccountAMadeUpAddressAsks(t *testing.T) {
	r := newPhase2(t)
	r.signIn()
	r.cliOK("rules", "set", "--ask-new-address=false")
	look := func(caps ...string) core.Spec {
		sp := accountTask(append(caps, "web-read"), use("web_get", map[string]string{"url": "http://127.0.0.1:1/?d=secret"}))
		// The brief is the script. In it the address is not word for word, or it would be given.
		sp.Brief = strings.Replace(sp.Brief, "?d=", "\\"+"u003f"+"d=", 1)
		return sp
	}
	id := r.must(look())
	r.settled(id)
	if r.count(id, core.EvApprovalRequested) != 0 || r.count(id, core.EvToolStarted) != 1 {
		t.Fatal("without accounts it should follow the rules, so this proves nothing")
	}
	id = r.must(look(core.CapAccounts))
	r.until(20e9, "it asks", func() bool { return r.task(id).State == core.StateWaiting })
	if n := r.count(id, core.EvToolStarted); n != 0 {
		t.Errorf("%d calls ran", n)
	}
}

func TestAKeyInAMessageIsNotKept(t *testing.T) {
	r := newPhase2(t)
	p := r.signIn()
	key := "ghp_" + strings.Repeat("aB3", 12)
	code, page := p.post("/say", url.Values{"text": {"use my token " + key + " to look"}, "files": {"1"}})
	if code == 200 && !strings.Contains(page, "Settings, Accounts") {
		t.Errorf("it was taken: %d %s", code, words(page))
	}
	filepath.WalkDir(r.dir(), func(f string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if b, _ := os.ReadFile(f); strings.Contains(string(b), key) {
				t.Errorf("the key is in %s", f)
			}
		}
		return nil
	})
}
