package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"zmora/internal/core"
	"zmora/internal/fake"
)

// hit is one message as a webhook received it.
type hit struct {
	at                    time.Time
	delivery, ts, sig, ev string
	body                  []byte
	failed                bool
}

type receiver struct {
	*httptest.Server
	mu   sync.Mutex
	hits []hit
	fail atomic.Int32 // how many more to answer with 500
}

func newReceiver(t *testing.T) *receiver {
	rc := &receiver{}
	rc.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		h := hit{at: time.Now(), delivery: r.Header.Get("Zmora-Delivery"), ts: r.Header.Get("Zmora-Timestamp"), sig: r.Header.Get("Zmora-Signature"), ev: r.Header.Get("Zmora-Event"), body: b}
		if h.failed = rc.fail.Load() > 0; h.failed {
			rc.fail.Add(-1)
			w.WriteHeader(500)
		}
		rc.mu.Lock()
		rc.hits = append(rc.hits, h)
		rc.mu.Unlock()
	}))
	t.Cleanup(rc.Close)
	return rc
}

// of returns what came about a task, failed tries too.
func (rc *receiver) of(id string) (out []hit) {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	for _, h := range rc.hits {
		if strings.Contains(string(h.body), id) {
			out = append(out, h)
		}
	}
	return out
}

var secretRE = regexp.MustCompile(`whsec_[0-9a-f]{64}`)

func TestAWebhookIsToldWhenATaskEndsOrAsks(t *testing.T) {
	r := newPhase2(t)
	rc := newReceiver(t)
	ada := r.signIn()
	before := r.settled(r.must(brief(fake.Script{Turns: []fake.Turn{finish()}})))

	// It sends data out, so only an owner names where to.
	token := tokenRE.FindString(words(ada.must("/people", "name", "Ben", "owner", "false")))
	jar, _ := cookiejar.New(nil)
	ben := &person{r, ada.base, &http.Client{Jar: jar, Timeout: 20 * time.Second}}
	ben.must("/login", "token", token)
	for _, who := range []string{"ada", "ben"} {
		if code, page := ben.post("/people/"+who+"/webhook", map[string][]string{"address": {rc.URL + "/in"}}); code != 409 || !strings.Contains(words(page), "only an owner") {
			t.Fatalf("ben set the webhook of %s: %d %s", who, code, words(page))
		}
	}
	if code, page := ada.post("/people/ada/webhook", map[string][]string{"address": {"http://example.com/in"}}); code != 409 || !strings.Contains(words(page), "https") {
		t.Fatalf("plain http to another machine: %d %s", code, words(page))
	}
	page := ada.must("/people/ada/webhook", "address", rc.URL+"/in")
	secret := secretRE.FindString(page)
	if secret == "" || strings.Contains(ada.get("/people"), secret) || !strings.Contains(words(ada.get("/people")), "Webhook: on") {
		t.Fatalf("the secret is not shown once: %s", words(page))
	}
	for _, f := range []string{r.data + "/config.json", r.dir() + "/log"} {
		if b, _ := os.ReadFile(f); strings.Contains(string(b), secret) || strings.Contains(string(b), rc.URL+"/in") {
			t.Errorf("%s has the secret or the address", f)
		}
	}

	ada.must("/people/ada/webhook", "op", "test")
	if tests := rc.of(`"event":"test"`); len(tests) != 1 || tests[0].ev != "test" || !strings.HasPrefix(tests[0].sig, "sha256=") {
		t.Fatalf("no test message: %+v", tests)
	}

	// An end: signed, one line of title, no result.
	sp := brief(fake.Script{Turns: []fake.Turn{finish()}})
	sp.Goal = "Count the lines"
	done := r.settled(r.must(sp))
	r.until(10*time.Second, "the end told", func() bool { return len(done.ID) > 0 && len(rc.of(done.ID)) == 1 })
	h := rc.of(done.ID)[0]
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(h.ts + "."))
	mac.Write(h.body)
	if h.sig != "sha256="+hex.EncodeToString(mac.Sum(nil)) || h.ev != "task.ended" || h.delivery == "" {
		t.Fatalf("not signed as documented: %+v", h)
	}
	var m map[string]string
	if err := json.Unmarshal(h.body, &m); err != nil || len(m) != 4 || m["event"] != "task.ended" || m["task_id"] != done.ID || m["state"] != core.StateDone || m["title"] != "Count the lines" {
		t.Fatalf("%v %s", err, h.body)
	}
	if strings.Contains(r.notes(), done.ID) || strings.Contains(string(h.body), "all steps") {
		t.Fatal("an end went to the others, or the result went out")
	}

	// A question goes to every way. One way fails, so the webhook's is written
	// down, and after a crash it is not sent there again.
	os.WriteFile(r.dir()+"/notify", []byte("#!/bin/sh\nexit 1\n"), 0o755)
	asking := r.must(asks(tricky))
	r.waiting(asking)
	r.until(10*time.Second, "the question told", func() bool { return len(rc.of(asking)) == 1 })
	r.until(10*time.Second, "the webhook's part on record", func() bool {
		for _, ev := range r.events(core.EvNoticeSent) {
			if strings.Contains(string(ev.Payload), `"way":"webhook"`) {
				return true
			}
		}
		return false
	})
	var q map[string]string
	json.Unmarshal(rc.of(asking)[0].body, &q)
	if q["event"] != "task.needs_answer" || q["state"] != core.StateWaiting || strings.Contains(string(rc.of(asking)[0].body), "anna@") {
		t.Fatalf("%s", rc.of(asking)[0].body)
	}
	kill9(r.daemon)
	os.WriteFile(r.dir()+"/notify", []byte("#!/bin/sh\ncat >> "+r.dir()+"/notes\necho >> "+r.dir()+"/notes\n"), 0o755)
	r.startDaemon()
	r.waitUp()
	r.until(10*time.Second, "the program told after the restart", func() bool { return strings.Contains(r.notes(), asking) })
	time.Sleep(time.Second)
	if n := len(rc.of(asking)); n != 1 {
		t.Fatalf("the webhook was told %d times", n)
	}
	if len(rc.of(before.ID)) != 0 {
		t.Fatal("a task that ended before the webhook was set was told")
	}

	// A refusal is tried again later, as the same delivery.
	rc.fail.Store(1)
	again := r.settled(r.must(brief(fake.Script{Turns: []fake.Turn{finish()}})))
	r.until(40*time.Second, "tried again", func() bool { return len(rc.of(again.ID)) == 2 })
	tries := rc.of(again.ID)
	if !tries[0].failed || tries[1].failed || tries[0].delivery != tries[1].delivery || tries[1].at.Sub(tries[0].at) < 10*time.Second {
		t.Fatalf("%+v", tries)
	}

	ada.base = r.webBase()
	ada.must("/people/ada/webhook", "op", "off")
	last := r.settled(r.must(brief(fake.Script{Turns: []fake.Turn{finish()}})))
	time.Sleep(2 * time.Second)
	if len(rc.of(last.ID)) != 0 {
		t.Fatal("told after it was stopped")
	}
}

// A webhook that takes messages and never answers must not keep a question from
// the other places for long, however many tasks ended before it.
func TestADeadWebhookHoldsUpNoQuestion(t *testing.T) {
	r := newPhase2(t)
	gone := make(chan struct{})
	dead := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, req *http.Request) {
		io.Copy(io.Discard, req.Body)
		select {
		case <-gone:
		case <-req.Context().Done():
		}
	}))
	defer dead.Close()
	defer close(gone)
	r.signIn().must("/people/ada/webhook", "address", dead.URL+"/in")
	for range 5 {
		r.settled(r.must(brief(fake.Script{Turns: []fake.Turn{finish()}})))
	}
	asking := r.must(asks(tricky))
	r.waiting(asking)
	r.until(30*time.Second, "the question told", func() bool { return strings.Contains(r.notes(), asking) })
}
