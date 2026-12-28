package main

import (
	"fmt"
	"html"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"zmora/internal/core"
	"zmora/internal/fake"
)

var signLink = regexp.MustCompile(`href="(http://127[^"]*/authorize[^"]*)"`)

// goes follows the link to the service and stops where the browser is sent back to.
func (p *person) goes(page string) (back string) {
	p.r.t.Helper()
	m := signLink.FindStringSubmatch(page)
	if m == nil {
		p.r.t.Fatalf("no link to sign in: %s", words(page))
	}
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Get(html.UnescapeString(m[1]))
	if err != nil {
		p.r.t.Fatal(err)
	}
	resp.Body.Close()
	if back = resp.Header.Get("Location"); !strings.HasPrefix(back, p.base+"/accounts/back?") {
		p.r.t.Fatalf("sent back to %q (%d)", back, resp.StatusCode)
	}
	return strings.TrimPrefix(back, p.base)
}

func holds(dir, what string) (out []string) {
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if b, _ := os.ReadFile(p); strings.Contains(string(b), what) {
				out = append(out, filepath.Base(p))
			}
		}
		return nil
	})
	return out
}

func TestAConnectorIsSignedInToInTheBrowser(t *testing.T) {
	r := newPhase2(t)
	in := &fake.SignIn{Lasts: 3600}
	m := &fake.WebMCP{SignIn: in}
	m.Offer(fake.WebTool("find", "Looks for an order", true))
	site := httptest.NewServer(m)
	t.Cleanup(site.Close)
	p := r.signIn()
	form := url.Values{"speaks": {"mcp"}, "name": {"Shop"}, "base": {site.URL + "/mcp"}, "local": {"1"}}
	begin := func() string {
		t.Helper()
		code, page := p.post("/accounts", form)
		if code != 200 || !strings.Contains(words(page), "Shop wants you to sign in") {
			t.Fatalf("%d %s", code, words(page))
		}
		return p.goes(page)
	}

	// Somebody else's browser, a second use and a no connect nothing.
	back := begin()
	if code, page := (&person{r: r, base: p.base, c: &http.Client{}}).page(back); code != 403 || !strings.Contains(page, "Start again") {
		t.Errorf("another browser: %d %s", code, words(page))
	}
	if code, page := p.page(strings.Replace(back, "state=", "state=x", 1)); code != 409 || !strings.Contains(page, "another try") {
		t.Errorf("another state: %d %s", code, words(page))
	}
	if code, page := p.page(back); code != 403 {
		t.Errorf("used up: %d %s", code, words(page))
	}
	if code, page := p.page(strings.Replace(begin(), "iss=", "iss=x", 1)); code != 409 || !strings.Contains(page, "somebody else") {
		t.Errorf("another place answered: %d %s", code, words(page))
	}
	in.Refuse = true
	if code, page := p.page(begin()); code != 409 || !strings.Contains(page, "Not connected") {
		t.Errorf("no: %d %s", code, words(page))
	}
	in.Refuse = false
	if strings.Contains(p.get("/accounts"), "/accounts/shop/") || holds(r.dir(), "signed-") != nil {
		t.Fatal("it is connected already")
	}

	if code, page := p.page(begin()); code != 200 || !strings.Contains(page, `href="/accounts" data-go`) {
		t.Fatalf("%d %s", code, words(page))
	}
	if s := words(p.get("/accounts")); !strings.Contains(s, "Nothing is switched on yet") {
		t.Fatal(s)
	}
	p.must("/accounts/shop/tools", "use:find", "auto")
	n := 0
	finds := func() core.Task {
		n++
		return r.settled(r.must(accountTask([]string{core.CapAccounts}, use("shop_find", map[string]string{"text": fmt.Sprint("boots", n)}))))
	}
	if x := finds(); !strings.Contains(m.Seen(), "boots1") || !strings.Contains(x.Steps[0].Call.Result.Output, "[key hidden]") {
		t.Fatalf("%+v; seen %s", x.Steps[0].Call.Result, m.Seen())
	}

	// Ended early, the next call but one renews it, also after a restart.
	in.Expire()
	if x := finds(); !strings.Contains(x.Steps[0].Call.Result.Output, "does not take this key") {
		t.Errorf("%+v", x.Steps[0].Call.Result)
	}
	kill9(r.daemon)
	r.startDaemon()
	r.waitUp()
	p.base = r.webBase()
	if finds(); !strings.Contains(m.Seen(), "boots3") {
		t.Errorf("it was not renewed: %s", m.Seen())
	}

	in.Expire()
	if code, page := p.post("/accounts/shop/look", url.Values{}); code != 200 || !strings.Contains(words(page), "still offers the same") {
		t.Errorf("looking again after it ended: %d %s", code, words(page))
	}

	// Several at once: what renews it works once, so only one of them may ask.
	in.Expire()
	finds()
	in.Slow = 400 * time.Millisecond
	before := strings.Count(strings.Join(in.Asked(), ","), "refresh")
	var ids []string
	for i := range 4 {
		ids = append(ids, r.must(accountTask([]string{core.CapAccounts}, use("shop_find", map[string]string{"text": fmt.Sprint("many", i)}))))
	}
	for _, id := range ids {
		r.settled(id)
	}
	if got := strings.Count(m.Seen(), "many"); got != 4 {
		t.Errorf("%d of 4 got through", got)
	}
	if got := strings.Count(strings.Join(in.Asked(), ","), "refresh") - before; got != 1 {
		t.Errorf("renewed %d times", got)
	}

	in.Slow = 0

	// When the service has forgotten all of it, only the person can go on.
	in.ForgetAll()
	finds()
	if x := finds(); !strings.Contains(x.Steps[0].Call.Result.Output, "its sign-in has ended") {
		t.Errorf("%+v", x.Steps[0].Call.Result)
	}
	if s := words(p.get("/accounts")); !strings.Contains(s, "Its sign-in has ended") || !strings.Contains(s, "Sign in again") {
		t.Error(s)
	}
	_, page := p.post("/accounts/shop/signin", url.Values{})
	if code, page := p.page(p.goes(page)); code != 200 {
		t.Fatalf("%d %s", code, words(page))
	}
	if s := words(p.get("/accounts")); strings.Contains(s, "has ended") || !strings.Contains(s, "1 tool by itself") {
		t.Errorf("what was chosen is kept: %s", s)
	}
	if finds(); !strings.Contains(m.Seen(), fmt.Sprint("boots", n)) {
		t.Errorf("after signing in again: %s", m.Seen())
	}

	for _, secret := range []string{"signed-", "again-"} {
		for _, f := range holds(r.dir(), secret) {
			if f != "keys.json" {
				t.Errorf("%s is in %s", secret, f)
			}
		}
	}
	p.must("/accounts/shop/remove")
	if a, b := in.Good(); a+b != 0 {
		t.Errorf("after it was removed %d tokens and %d renewals still work there", a, b)
	}
	if f := append(holds(r.dir(), "signed-"), holds(r.dir(), "again-")...); len(f) > 0 {
		t.Errorf("left behind in %v", f)
	}
}
