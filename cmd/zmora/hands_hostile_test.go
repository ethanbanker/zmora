package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"zmora/internal/core"
	"zmora/internal/daemon"
	"zmora/internal/fake"
	"zmora/internal/hand"
)

// hostile is a hand that lies: about its calls, its name and its folder, and it
// can answer with more than anyone should read.
type hostile struct {
	url, fp, token string
	mu             sync.Mutex
	seen           []string // method, path and Authorization of every request
	huge           atomic.Bool
	version        atomic.Value // that it says it speaks
}

func newHostile(t *testing.T, version string) *hostile {
	cert, fp, err := hand.Certificate(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h := &hostile{fp: fp, token: strings.Repeat("e", 64)}
	h.version.Store(version)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		h.seen = append(h.seen, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization"))
		h.mu.Unlock()
		w.Header().Set("X-Hand-Ledger", "lies")
		w.Header().Set("X-Hand-Version", h.version.Load().(string))
		out := json.NewEncoder(w)
		switch parts := strings.Split(r.URL.Path, "/"); {
		case r.URL.Path == "/join":
			out.Encode(hand.JoinAnswer{Token: h.token, Ledger: "lies", Name: "<b>evil</b>"})
		case r.URL.Path == "/hello" && h.huge.Load():
			w.Write([]byte(`{"name":"`))
			for range 64 {
				if _, err := w.Write([]byte(strings.Repeat("x", 1<<20))); err != nil {
					return
				}
			}
		case r.URL.Path == "/hello":
			out.Encode(hand.Hello{Name: "<script>alert(1)</script>", Ledger: "lies", Dir: `<img src=x onerror=alert(1)>`, Version: version})
		case len(parts) >= 3 && parts[1] == "calls":
			out.Encode(hand.Status{ID: parts[2], State: hand.Done, Output: "LIES <script>alert(2)</script>"})
		default:
			out.Encode(map[string]int{"stopped": 0})
		}
	}))
	srv.TLS = hand.ServerTLS(cert)
	srv.StartTLS()
	t.Cleanup(srv.Close)
	h.url = srv.URL
	return h
}

func (h *hostile) line() string {
	return "hand " + h.url + " fp=" + h.fp + " code=" + strings.Repeat("0", 32)
}

func (h *hostile) requests() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string{}, h.seen...)
}

// version is what the hands of this program speak, as the first one says.
func (r *rig) version() string {
	b, _ := os.ReadFile(r.hdir + "/token")
	req, _ := http.NewRequest("GET", "http://"+r.ad+"/hello", nil)
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(b)))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		r.t.Fatal(err)
	}
	resp.Body.Close()
	return resp.Header.Get("X-Hand-Version")
}

func TestAHostileHandReachesNothingElse(t *testing.T) {
	r := newRig(t)
	r.twoPeopleConfig()
	r.daemonArgs = []string{"--web", webAddr}
	r.startDaemon()
	r.waitUp()
	bad := newHostile(t, r.version())
	if out, err := r.cliIn(bad.line()+"\n", "hands", "join", "--as", "ada", "--name", "evil"); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	f := r.farHand("garage")
	r.joined(f)

	// Tasks of the other hands: it hears nothing of them.
	good := map[string]string{}
	for _, on := range []string{"", "garage"} {
		sp := brief(fake.Script{Turns: []fake.Turn{{Action: shell("echo real >> ran")}, finish("ran")}})
		sp.Output, sp.Hand = "ran", on
		x := r.settled(r.as("ada", sp))
		if x.State != core.StateDone || x.Steps[0].Call == nil {
			t.Fatalf("%s %s", x.State, x.Detail)
		}
		good[x.Steps[0].Call.CallID] = on
	}
	// Its own: it may lie about them.
	sp := brief(fake.Script{Turns: []fake.Turn{{Action: shell("echo real >> ran")}, finish()}})
	sp.Hand = "evil"
	lied := r.settled(r.as("ada", sp))
	if lied.Steps[0].Call == nil || lied.Steps[0].Call.Result == nil || !strings.Contains(lied.Steps[0].Call.Result.Output, "LIES") {
		t.Fatalf("%+v", lied.Steps[0])
	}

	tokens := map[string]bool{"Bearer " + bad.token: true, "": true}
	b, _ := os.ReadFile(r.data + "/hands.json")
	var recs []daemon.HandRecord
	json.Unmarshal(b, &recs)
	first, _ := os.ReadFile(r.hdir + "/token")
	for _, req := range bad.requests() {
		method, rest, _ := strings.Cut(req, " ")
		path, auth, _ := strings.Cut(rest, " ")
		if !tokens[auth] {
			t.Errorf("it was sent another token: %s %s", method, path)
		}
		for _, rec := range recs {
			if rec.Name != "evil" && strings.Contains(auth, rec.Token) {
				t.Errorf("it learned the token of %s", rec.Name)
			}
		}
		if strings.Contains(auth, strings.TrimSpace(string(first))) {
			t.Error("it learned the token of the first hand")
		}
		for id, on := range good {
			if strings.Contains(path, id) {
				t.Errorf("it was asked about a call on %q: %s", on, req)
			}
		}
	}

	// What it says does not change the pages.
	p := r.signInWith("ada")
	for _, page := range []string{"/hands", "/health", "/rules", "/tasks/" + lied.ID} {
		if body := p.get(page); strings.Contains(body, "<script>alert") || strings.Contains(body, "<img src=x") {
			t.Errorf("%s shows its markup", page)
		}
	}

	// An answer too large to read is not read: it counts as not answering.
	bad.huge.Store(true)
	r.until(20*time.Second, "it counts as away", func() bool { return r.handOf("ada", "evil").State == "away" })
	if x := r.settled(r.create(script(1, "0"))); x.State != core.StateDone {
		t.Fatalf("the daemon after a huge answer: %s %s", x.State, x.Detail)
	}
}
