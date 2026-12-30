package main

import (
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
)

// What a person had forgotten is not told to a later task, and does not come back when
// the program starts again, nor when its index is made again from the log. It
// is listed under Forgotten, and restoring it there brings it back.
func TestForgottenByAPerson(t *testing.T) {
	r := newPhase2(t)
	p := r.signIn()
	r.settled(p.said(nil, turnsJSON(answer("The Kestrel lighthouse tower at Westhaven is 90 m high."))).ID)
	asked := func() string {
		x := r.settled(p.said(nil, turnsJSON(answer("The Kestrel lighthouse at Westhaven: no idea."))).ID)
		return x.Spec.Remembered
	}
	if got := asked(); !strings.Contains(got, "90 m high") {
		t.Fatalf("not remembered at first: %q", got)
	}
	m := regexp.MustCompile(`(?s)90 m high.*?action="/memory/forget".*?name="id" value="([^"]+)"`).FindStringSubmatch(p.get("/memory?q=Kestrel+tower"))
	if m == nil {
		t.Fatal("the page has no way to forget it")
	}
	f := url.Values{"id": {m[1]}}
	if code, _ := r.stranger().post("/memory/forget", f); code == 200 {
		t.Error("a stranger can have it forgotten")
	}
	if code, page := p.post("/memory/forget", f); code != 200 ||
		!strings.Contains(page, "Forgotten") || !strings.Contains(page, `action="/memory/restore"`) {
		t.Fatalf("%d, or no way to restore it on the page", code)
	}
	gone := func(when string) {
		t.Helper()
		if got := asked(); strings.Contains(got, "90 m high") {
			t.Errorf("%s: %q", when, got)
		}
	}
	gone("right after")
	for _, when := range []string{"after a restart", "after the index was made again"} {
		kill9(r.daemon)
		if strings.Contains(when, "index") {
			if err := os.Remove(r.data + "/memory.db"); err != nil {
				t.Fatal(err)
			}
		}
		r.startDaemon()
		r.waitUp()
		p = r.signIn()
		gone(when)
	}
	// Restoring from the Forgotten list brings it back, even after the index
	// was made again from the log.
	page := p.get("/memory")
	forms := regexp.MustCompile(`action="/memory/restore"[^>]*><input type="hidden" name="id" value="([^"]+)"`).FindAllStringSubmatch(page, -1)
	if len(forms) == 0 {
		t.Fatal("the Forgotten list has no way to restore it")
	}
	if code, _ := r.stranger().post("/memory/restore", url.Values{"id": {forms[0][1]}}); code == 200 {
		t.Error("a stranger can restore it")
	}
	for _, form := range forms {
		if code, _ := p.post("/memory/restore", url.Values{"id": {form[1]}}); code != 200 {
			t.Fatalf("restore %s: %d", form[1], code)
		}
	}
	if got := asked(); !strings.Contains(got, "90 m high") {
		t.Fatalf("not remembered after restore: %q", got)
	}
}
