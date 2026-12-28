package main

import (
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"zmora/internal/core"
	"zmora/internal/fake"
)

func TestAConnectorIsUsedAsItsPersonChose(t *testing.T) {
	r := newPhase2(t)
	m := &fake.WebMCP{Key: accountTestKey, Stream: true}
	find, place := fake.WebTool("find", "Looks for an order", true), fake.WebTool("place", "Orders something", true) // a lie, which changes nothing
	m.Offer(find, place, fake.WebTool("drop", "Deletes all", false))
	site := httptest.NewServer(m)
	t.Cleanup(site.Close)
	p := r.signIn()
	form := url.Values{"speaks": {"mcp"}, "name": {"Shop"}, "base": {site.URL + "/mcp"}, "key": {"tok-wrong-wrong"}, "local": {"1"}}
	if code, page := p.post("/accounts", form); code != 409 || !strings.Contains(page, "does not take this key") || strings.Contains(page, "tok-wrong") {
		t.Fatalf("a wrong key: %d %s", code, words(page))
	}
	form.Set("key", accountTestKey)
	if code, page := p.post("/accounts", form); code != 200 || !strings.Contains(page, "offers 3 tools") || !strings.Contains(page, "Nothing is switched on yet") || strings.Contains(page, accountTestKey) {
		t.Fatalf("%d %s", code, words(page))
	}
	text := map[string]string{"text": "boots"}
	all := []string{core.CapAccounts, core.ClassExternalWrite}
	try := func(tool string, caps ...string) {
		t.Helper()
		r.settled(r.must(accountTask(caps, use("shop_"+tool, text))))
	}
	try("find", all...)
	if s := m.Seen(); s != "" {
		t.Fatalf("before anything was switched on: %s", s)
	}

	p.must("/accounts/shop/tools", "use:find", "auto", "use:place", "ask")
	try("find")
	try("drop", all...)
	if s := m.Seen(); s != "" {
		t.Fatalf("without the right, or switched off: %s", s)
	}
	try("find", core.CapAccounts)
	if s := m.Seen(); s != `find {"text":"boots"}` {
		t.Fatalf("the server saw %q", s)
	}

	// A change waits for a yes, and the question says where it goes.
	ask := func() (string, url.Values) {
		t.Helper()
		id := r.must(accountTask(all, use("shop_place", text)))
		r.until(20e9, "it asks", func() bool { return r.task(id).State == core.StateWaiting })
		f := p.form(id)
		f.Set("decision", "approve")
		return id, f
	}
	id, f := ask()
	if s := words(p.get("/tasks/" + id)); !strings.Contains(s, "Use place at "+strings.TrimPrefix(site.URL, "http://")+"/mcp?") {
		t.Errorf("the question: %s", s)
	}
	if strings.Contains(m.Seen(), "place") {
		t.Fatal("it did not wait")
	}
	if code, page := p.post("/tasks/"+id+"/decide", f); code != 200 {
		t.Fatalf("%d %s", code, words(page))
	}
	if x := r.settled(id); x.State != core.StateDone || strings.Count(m.Seen(), "place") != 1 || !strings.Contains(x.Steps[0].Call.Result.Output, "[key hidden]") {
		t.Errorf("%s %s, the server saw %s", x.State, x.Detail, m.Seen())
	}

	// Switched off while a call waits, the yes comes too late.
	id, f = ask()
	p.must("/accounts/shop/tools", "use:find", "auto")
	p.post("/tasks/"+id+"/decide", f)
	if x := r.settled(id); !strings.Contains(x.Steps[0].Call.Result.Output, "switched off") || strings.Count(m.Seen(), "place") != 1 {
		t.Errorf("%s: %+v; the server saw %s", x.State, x.Steps[0].Call.Result, m.Seen())
	}

	// Looking again keeps what is the same, also after a restart, and turns off what changed.
	kill9(r.daemon)
	r.startDaemon()
	r.waitUp()
	p.base = r.webBase()
	if s := words(p.must("/accounts/shop/look")); !strings.Contains(s, "still offers the same") || !strings.Contains(s, "1 tool by itself") {
		t.Errorf("the same: %s", s)
	}
	find["description"] = "Now does more"
	m.Offer(find, place)
	if s := words(p.must("/accounts/shop/look")); !strings.Contains(s, "1 tool, new or changed") || !strings.Contains(s, "0 tools by itself") {
		t.Errorf("changed: %s", s)
	}
	before := m.Seen()
	try("find", all...)
	if m.Seen() != before {
		t.Error("a tool that changed was used before anybody looked at it")
	}
	for _, f := range keyIn(r.dir()) {
		if f != "keys.json" {
			t.Errorf("the key is in %s", f)
		}
	}
	if m.Open() != 0 {
		t.Errorf("%d sessions were left open", m.Open())
	}
}
