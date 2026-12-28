package main

import (
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"zmora/internal/core"
	"zmora/internal/fake"
	"zmora/internal/hand"
)

const shopWord = "open-sesame-5521"

// newShop is a site with an order form and a page only somebody signed in sees.
func newShop(t *testing.T) *httptest.Server {
	mux := http.NewServeMux()
	page := func(w http.ResponseWriter, s string) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, `<style>input,button{position:absolute;left:100px;width:300px;height:40px}input{top:100px}button{top:200px}</style>`+s)
	}
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		page(w, `<title>Shop</title><form action="/order"><input name="n" aria-label="Your name"><button>Order</button></form>`)
	})
	mux.HandleFunc("GET /order", func(w http.ResponseWriter, r *http.Request) {
		page(w, `<title>Sign in</title><p>Thanks `+r.FormValue("n")+`. Sign in to go on.</p><form action="/in" method="post"><input type="password" name="p" aria-label="Password"><button>Sign in</button></form>`)
	})
	mux.HandleFunc("POST /in", func(w http.ResponseWriter, r *http.Request) {
		if r.FormValue("p") == shopWord {
			http.SetCookie(w, &http.Cookie{Name: "in", Value: "yes"})
		}
		http.Redirect(w, r, "/mine", 303)
	})
	mux.HandleFunc("GET /mine", func(w http.ResponseWriter, r *http.Request) {
		if c, _ := r.Cookie("in"); c == nil {
			page(w, `<title>Mine</title><p>Nobody is signed in.</p>`)
			return
		}
		page(w, `<title>Mine</title><p>Order 77 is on its way.</p>`)
	})
	s := httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return s
}

func browserRig(t *testing.T) *rig {
	if hand.FindBrowser() == "" {
		t.Skip("no Chromium on this machine")
	}
	r := newPhase2(t)
	kill9(r.hand)
	r.handArgs = append(r.handArgs, "--browser", "auto")
	r.startHand()
	return r
}

type shownBrowser struct {
	hand.BrowserState
	Question, Error string
}

// uses sends one thing a person does in a task's browser.
func (p *person) uses(id string, in hand.BrowserInput) (int, shownBrowser) {
	b, _ := json.Marshal(in)
	req, _ := http.NewRequest("POST", p.base+"/tasks/"+id+"/browser", strings.NewReader(string(b)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", p.base)
	code, s := p.do(req)
	var st shownBrowser
	json.Unmarshal([]byte(s), &st)
	return code, st
}

func (p *person) watches(id string) (st shownBrowser) {
	json.Unmarshal([]byte(p.get("/tasks/"+id+"/browser/state")), &st)
	return st
}

// A task fills in a form after a yes, asks its person to sign in, and goes on where they
// left the page. What they typed is nowhere but on that page.
func TestAPersonSignsInForATask(t *testing.T) {
	r, shop := browserRig(t), newShop(t)
	ada := r.signIn()
	host := strings.TrimPrefix(shop.URL, "http://")
	sp := brief(fake.Script{Turns: []fake.Turn{
		use(core.Browse, core.BrowseInput{URL: shop.URL + "/"}),
		use(core.BrowseAct, core.BrowseSteps{Site: host, Steps: []core.BrowseStep{{Do: "type", At: 1, Says: "Your name", Text: "Ada"}, {Do: "press", At: 2, Says: "Order"}}}),
		{Action: core.Action{Kind: core.ActBlocked, Reason: "Please sign in to the shop."}},
		use(core.Browse, core.BrowseInput{}),
		{SleepMS: 1500, Action: finish().Action},
	}})
	sp.Goal = "Order from " + shop.URL + "/"
	sp.Capabilities = []string{core.ClassRead, core.ClassWork, "web-read", core.ClassExternalWrite}
	id, err := r.submit(sp)
	if err != nil {
		t.Fatal(err)
	}
	a := r.waiting(id)
	if a.Tool != core.BrowseAct {
		t.Fatalf("asked about %s", a.Tool)
	}
	page := words(ada.get("/tasks/" + id))
	for _, want := range []string{"Do this on " + host + "?", "Type “Ada” into “Your name”", "Press “Order”", "Yes, do it", "Watch its browser"} {
		if !strings.Contains(page, want) {
			t.Errorf("no %q on the page:\n%s", want, page)
		}
	}
	if st := ada.watches(id); !st.Open || st.Title != "Shop" || st.Picture == "" || st.Held {
		t.Errorf("%+v", st)
	}
	if b := ada.get("/tasks/" + id + "/browser/picture"); !strings.HasPrefix(b, "\xff\xd8\xff") {
		t.Errorf("no picture: %.40q", b)
	}
	if code, st := ada.uses(id, hand.BrowserInput{Do: "press", X: .2, Y: .2}); code != 409 || !strings.Contains(st.Error, "take over") {
		t.Errorf("pressed without taking over: %d %+v", code, st)
	}
	ada.press(id, "approve", nil)

	r.until(20*time.Second, "the question", func() bool { return r.task(id).State == core.StateBlocked })
	if st := ada.watches(id); st.Question != "Please sign in to the shop." || st.Title != "Sign in" {
		t.Fatalf("%+v", st)
	}
	do := func(in hand.BrowserInput) {
		t.Helper()
		if code, st := ada.uses(id, in); code != 200 {
			t.Fatalf("%+v: %d %s", in, code, st.Error)
		}
	}
	do(hand.BrowserInput{Do: "take"})
	do(hand.BrowserInput{Do: "press", X: 200. / 1100, Y: 120. / 720})
	if st := ada.watches(id); !st.Held || st.Focus != "secret" {
		t.Errorf("%+v", st)
	}
	do(hand.BrowserInput{Do: "type", Text: shopWord})
	do(hand.BrowserInput{Do: "key", Text: "Enter"})
	r.until(5*time.Second, "signed in", func() bool { return ada.watches(id).Title == "Mine" })
	do(hand.BrowserInput{Do: "done"})
	done := r.settled(id)
	if done.State != core.StateDone {
		t.Fatalf("%s %s %s", done.State, done.Reason, done.Detail)
	}
	if got := done.Steps[3].Call; got == nil || got.Result == nil || !strings.Contains(got.Result.Output, "Order 77 is on its way") {
		t.Errorf("it did not see the page as they left it: %+v", done.Steps[3])
	}
	if !slices.Contains(done.Ask, core.AskMadeUp) || r.count(id, core.EvBrowserTaken) != 1 || r.count(id, core.EvBrowserGiven) != 1 {
		t.Errorf("ask %v, taken %d, given %d", done.Ask, r.count(id, core.EvBrowserTaken), r.count(id, core.EvBrowserGiven))
	}
	page = words(ada.get("/tasks/" + id))
	for _, want := range []string{"took over the browser", "What they did there is not written down", "gave the browser back"} {
		if !strings.Contains(page, want) {
			t.Errorf("no %q in the story:\n%s", want, page)
		}
	}
	r.until(5*time.Second, "closed", func() bool { return !ada.watches(id).Open })
	filepath.WalkDir(r.dir(), func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if b, _ := os.ReadFile(p); strings.Contains(string(b), shopWord) {
				t.Error("the password is in", p)
			}
		}
		return nil
	})
	r.checkReplay()
}

// Whoever else can open the task cannot open its browser: its person may be signed in there.
func TestABrowserIsForItsPersonOnly(t *testing.T) {
	r, shop := browserRig(t), newShop(t)
	ada := r.signIn()
	sp := brief(fake.Script{Turns: []fake.Turn{use(core.Browse, core.BrowseInput{URL: shop.URL + "/"}), {Action: core.Action{Kind: core.ActBlocked, Reason: "Well?"}}}})
	sp.Goal, sp.Capabilities = "Look at "+shop.URL+"/", []string{core.ClassRead, "web-read"}
	id, err := r.submit(sp)
	if err != nil {
		t.Fatal(err)
	}
	r.until(20*time.Second, "the question", func() bool { return r.task(id).State == core.StateBlocked })
	nobody := r.stranger()
	for _, path := range []string{"", "/state", "/picture"} {
		if b := nobody.get("/tasks/" + id + "/browser" + path); strings.Contains(b, "Shop") || strings.HasPrefix(b, "\xff\xd8") {
			t.Errorf("%q answers somebody who is not signed in", path)
		}
	}
	if code, _ := nobody.uses(id, hand.BrowserInput{Do: "take"}); code == 200 {
		t.Error("a stranger took it over")
	}
	// Another site cannot make a signed-in browser do it.
	req, _ := http.NewRequest("POST", ada.base+"/tasks/"+id+"/browser", strings.NewReader(`{"do":"take"}`))
	req.Header.Set("Origin", "https://evil.example")
	if code, _ := ada.do(req); code == 200 || ada.watches(id).Held {
		t.Error("taken over from another site")
	}
	// A task that has no right to read the web has no browser at all.
	sp.Capabilities = []string{core.ClassRead}
	sp.Brief = brief(fake.Script{Turns: []fake.Turn{use(core.Browse, core.BrowseInput{URL: shop.URL + "/"}), finish()}}).Brief
	no, err := r.submit(sp)
	if err != nil {
		t.Fatal(err)
	}
	if got := r.settled(no); len(got.Steps) == 0 || got.Steps[0].Call != nil && got.Steps[0].Call.State != core.CallRequested {
		t.Errorf("%+v", got.Steps)
	}
	ada.post("/tasks/"+id+"/kill", url.Values{})
	r.until(5*time.Second, "closed", func() bool { return !ada.watches(id).Open })
}
