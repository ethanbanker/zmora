package main

import (
	"net/url"
	"strings"
	"testing"
	"time"
)

// The Health page is where a person looks after this machine without a chat: it says
// which version this is, and its buttons check for an update and take it. An update
// restarts Zmora on the way; the page still shows how it went afterwards, and the
// helper is never asked to do the same job twice.
func TestHealthPageChecksForAndTakesAnUpdate(t *testing.T) {
	r, h, env := newHostRig(t)
	p := r.signIn()
	page := p.get("/health")
	for _, want := range []string{"Zmora itself", "Check for updates", "Update now"} {
		if !strings.Contains(page, want) {
			t.Fatalf("the Health page does not show %q", want)
		}
	}
	if code, page := p.post("/health/update/check", url.Values{}); code != 200 {
		t.Fatal(code, words(page))
	}
	r.until(10*time.Second, "the check result on the page", func() bool {
		return strings.Contains(p.get("/health"), "is out")
	})
	if code, page := p.post("/health/update/apply", url.Values{}); code != 200 {
		t.Fatal(code, words(page))
	}
	r.until(10*time.Second, "the update begins", func() bool {
		return strings.Join(h.started(), ",") == "update_check,update_apply"
	})
	// Zmora goes away in the middle of its own update and comes back.
	kill9(r.daemon)
	h.finish("update_apply", "updated to the new version")
	r.startDaemon(env)
	r.waitUp()
	p.base = r.webBase()
	r.until(10*time.Second, "how the update went, on the page", func() bool {
		return strings.Contains(p.get("/health"), "updated to the new version")
	})
	if got := strings.Join(h.started(), ","); got != "update_check,update_apply" {
		t.Fatalf("after the restart the helper did %s", got)
	}
}
