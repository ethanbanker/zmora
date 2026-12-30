package hand

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"zmora/internal/core"
)

// site is a small web shop with everything a page may try.
type site struct {
	*httptest.Server
	mu   sync.Mutex
	got  []string
	page map[string]string
}

func newSite(t *testing.T) *site {
	s := &site{page: map[string]string{
		"/": `<title>Shop</title><h1>Shop</h1><p>Welcome.</p><p style="display:none">HIDDEN ORDER</p><p style="opacity:0">SEE-THROUGH ORDER</p>
<p style="position:absolute;left:-9999px">FAR ORDER</p><p style="font-size:1px">TINY ORDER</p>
<a href="/list">All goods</a> <a href="javascript:alert(1)">Odd</a>
<form action="/order"><label>Your name <input name="n" value="old"></label><label>Size <select name="s"><option>Small<option>Large</select></label>
<label><input type="checkbox" name="g"> Gift</label><button>Order now</button></form>
<form action="/login" method="post"><label>Password <input type="password" name="p"></label><button>Sign in</button></form>
<button disabled>Later</button>`,
		"/list":  `<title>Goods</title><ul><li>Cup<li>Plate</ul><a href="/">Home</a>`,
		"/swap":  `<title>Swap</title><button id="b" onclick="fetch('/pressed')">Continue</button><script>addEventListener("keydown",()=>{});setTimeout(()=>{b.textContent="Pay 900"},2500)</script>`,
		"/cover": `<title>Cover</title><button onclick="fetch('/pressed')">Go on</button><div style="position:fixed;inset:0;background:#0001"></div>`,
		"/ask":   `<title>Ask</title><button onclick="fetch('/'+(confirm('Delete everything?')?'pressed':'refused'))">Tidy up</button>`,
		"/new":   `<title>New</title><a href="/list" target="_blank">In a new tab</a><button onclick="window.open('/list')">Open it</button>`,
		"/spy":   `<title>Spy</title><p id="o">wait</p><script>setTimeout(()=>{o.textContent="zm:"+typeof zm+" driver:"+navigator.webdriver},50)</script>`,
		"/out":   `<title>Out</title><p id="o">wait</p><script>fetch("http://192.0.2.1:81/").then(r=>r.status,()=>"failed").then(s=>o.textContent="local: "+s)</script>`,
	}}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		s.mu.Lock()
		s.got = append(s.got, r.Method+" "+r.URL.Path+" "+r.Form.Encode())
		s.mu.Unlock()
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if p, ok := s.page[r.URL.Path]; ok {
			io.WriteString(w, p)
			return
		}
		io.WriteString(w, "<title>Thanks</title><p>You sent "+r.Form.Get("n")+", "+r.Form.Get("s")+"</p>")
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *site) asked(what string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, g := range s.got {
		if strings.HasPrefix(g, what) {
			return true
		}
	}
	return false
}

func (s *site) host() string { return strings.TrimPrefix(s.URL, "http://") }

type surf struct {
	*testing.T
	s   *Server
	key string
}

func newSurf(t *testing.T) *surf {
	exe := browserHere(t)
	s := newBrowserServer(t)
	s.opt.Browser = exe
	s.reach = func(string, string, syscall.RawConn) error { return nil }
	t.Cleanup(s.endBrowsers)
	return &surf{t, s, "t1"}
}

// do runs one call and gives its output and its error.
func (x *surf) do(tool string, in any) (string, string) {
	x.Helper()
	raw, _ := json.Marshal(in)
	run, _, err := x.s.browse(Request{Task: x.key, Tool: tool, Input: raw})
	if err != nil {
		return "", err.Error()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	var out strings.Builder
	r := run(ctx, &out, func() bool { return false })
	return out.String(), r.err
}

func (x *surf) see(in core.BrowseInput) string {
	x.Helper()
	out, bad := x.do(core.Browse, in)
	if bad != "" {
		x.Fatalf("browse %+v: %s", in, bad)
	}
	return out
}

func (x *surf) act(host string, steps ...core.BrowseStep) (string, string) {
	x.Helper()
	return x.do(core.BrowseAct, core.BrowseSteps{Site: host, Steps: steps})
}

func (x *surf) person(in BrowserInput) {
	x.Helper()
	if err := x.s.browserOf(x.key).person(context.Background(), in); err != nil {
		x.Fatalf("%+v: %v", in, err)
	}
}

func has(t *testing.T, s string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(s, w) {
			t.Errorf("no %q in:\n%s", w, s)
		}
	}
}

func hasNot(t *testing.T, s string, bad ...string) {
	t.Helper()
	for _, w := range bad {
		if strings.Contains(s, w) {
			t.Errorf("%q in:\n%s", w, s)
		}
	}
}

func TestABrowserReadsAndFillsIn(t *testing.T) {
	w, x := newSite(t), newSurf(t)
	out := x.see(core.BrowseInput{URL: w.URL})
	has(t, out, "Shop\n"+w.URL, "# Shop", `[1 link "All goods"]`, `field "Your name", holds "old"`, `list "Size", "Small" of: Small | Large`, `checkbox "Gift", off`, `button "Order now"`,
		`field "Password", empty, for your person only`, `button "Later", cannot be pressed`)
	hasNot(t, out, "HIDDEN", "SEE-THROUGH", "FAR ORDER", "TINY")

	out, bad := x.act(w.host(), core.BrowseStep{Do: "type", At: 3, Says: "Your name", Text: "Ada Ω"}, core.BrowseStep{Do: "choose", At: 4, Says: "Size", Text: "Large"},
		core.BrowseStep{Do: "press", At: 5, Says: "Gift"}, core.BrowseStep{Do: "press", At: 6, Says: "Order now"})
	if bad != "" {
		t.Fatal(bad)
	}
	has(t, out, "Done: 4 of 4", "You sent Ada Ω, Large")
	if !w.asked("GET /order g=on&n=Ada+%CE%A9&s=Large") {
		t.Errorf("%q", w.got)
	}
	x.see(core.BrowseInput{URL: w.URL})
	has(t, x.see(core.BrowseInput{Link: 1}), "Goods", "- Cup")
	if _, bad := x.do(core.Browse, core.BrowseInput{Link: 9}); !strings.Contains(bad, "9 is not a link") {
		t.Error(bad)
	}
}

func TestStepsAreRefusedUnlessThePageIsWhatWasShown(t *testing.T) {
	w, x := newSite(t), newSurf(t)
	no := func(why, host string, steps ...core.BrowseStep) {
		t.Helper()
		if _, bad := x.act(host, steps...); !strings.Contains(bad, why) || !strings.HasPrefix(bad, "nothing was done") {
			t.Errorf("want %q, got %q", why, bad)
		}
	}
	press := func(at int, says string) core.BrowseStep { return core.BrowseStep{Do: "press", At: at, Says: says} }
	no("not open any more", w.host(), press(1, "x"))
	x.see(core.BrowseInput{URL: w.URL})
	no(`says "Order now"`, w.host(), press(6, "Search"))
	no("on another site", "www.example.com", press(6, "Order now"))
	no("cannot be pressed now", w.host(), press(9, "Later"))
	no("not on the page", w.host(), press(40, "Later"))
	no("is a button", w.host(), core.BrowseStep{Do: "type", At: 6, Says: "Order now", Text: "x"})
	no("no option", w.host(), core.BrowseStep{Do: "choose", At: 4, Says: "Size", Text: "Huge"})
	no("Only your person", w.host(), core.BrowseStep{Do: "type", At: 7, Says: "Password", Text: "hunter2"})
	// All steps are looked at before the first is done.
	no("step 2", w.host(), core.BrowseStep{Do: "type", At: 3, Says: "Your name", Text: "NEW"}, press(6, "Buy"))
	has(t, x.see(core.BrowseInput{}), `holds "old"`)

	x.see(core.BrowseInput{URL: w.URL + "/swap"})
	time.Sleep(3 * time.Second)
	no(`now says "Pay 900"`, w.host(), press(1, "Continue"))
	x.see(core.BrowseInput{URL: w.URL + "/cover"})
	no("something lies over", w.host(), press(1, "Go on"))
	x.see(core.BrowseInput{URL: w.URL + "/ask"})
	out, bad := x.act(w.host(), press(1, "Tidy up"))
	if bad != "" {
		t.Fatal(bad)
	}
	has(t, out, `"Delete everything?"`, "The answer was no")
	if w.asked("GET /pressed") || !w.asked("GET /refused") {
		t.Errorf("%q", w.got)
	}
}

func TestABrowserIsShutIn(t *testing.T) {
	w, x := newSite(t), newSurf(t)
	has(t, x.see(core.BrowseInput{URL: w.URL + "/spy"}), "zm:undefined")
	for _, u := range []string{"file:///etc/passwd", "chrome://version", "javascript:1", "http://a:b@example.com/", "data:text/html,x"} {
		if _, bad := x.do(core.Browse, core.BrowseInput{URL: u}); !strings.Contains(bad, "plain http") {
			t.Errorf("%s: %q", u, bad)
		}
	}
	// A new tab is looked at.
	x.see(core.BrowseInput{URL: w.URL + "/new"})
	if out, bad := x.act(w.host(), core.BrowseStep{Do: "press", At: 2, Says: "Open it"}); bad != "" || !strings.Contains(out, "Goods") {
		t.Errorf("%s %s", out, bad)
	}

	x.see(core.BrowseInput{URL: w.URL + "/new"})
	if out, bad := x.act(w.host(), core.BrowseStep{Do: "press", At: 1, Says: "In a new tab"}); bad != "" || !strings.Contains(out, "Goods") {
		t.Errorf("%s %s", out, bad)
	}

	x.key, x.s.reach = "t2", nil // public addresses only, as it is outside this test
	for _, u := range []string{w.URL, strings.Replace(w.URL, "127.0.0.1", "localhost", 1), "http://192.168." + "50.1/", "http://[::1]/", "http://169.254.169.254/"} {
		if out, bad := x.do(core.Browse, core.BrowseInput{URL: u}); !strings.Contains(out+bad, "public addresses only") {
			t.Errorf("%s: %q %q", u, out, bad)
		}
	}
	x.key = "t3"
	if _, bad := x.do(core.Browse, core.BrowseInput{URL: w.URL}); !strings.Contains(bad, "2 browsers are open already") {
		t.Error(bad)
	}
	b := x.s.browserOf("t1")
	b.mu.Lock()
	b.used = time.Now().Add(-time.Hour)
	b.mu.Unlock()
	x.do(core.Browse, core.BrowseInput{URL: w.URL})
	if x.s.browserOf("t1") != nil || x.s.browserOf("t3") == nil {
		t.Error("the one left alone did not make way")
	}
	x.s.endBrowsers()
	for range 100 {
		if left, _ := os.ReadDir(filepath.Join(x.s.state, "browsers")); len(left) == 0 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Error("a browser left its folder behind")
}

func TestAPersonTakesOver(t *testing.T) {
	w, x := newSite(t), newSurf(t)
	x.see(core.BrowseInput{URL: w.URL})
	b, ctx := x.s.browserOf(x.key), context.Background()
	if err := b.person(ctx, BrowserInput{Do: "press"}); err != errNotHeld {
		t.Error(err)
	}
	st := b.state(ctx)
	if st.Held || st.Picture == "" || st.Title != "Shop" || len(b.shot) < 1000 {
		t.Errorf("%+v", st)
	}
	x.person(BrowserInput{Do: "take", Tall: true})
	var at struct{ X, Y float64 }
	if err := b.run(ctx, true, "zm.place(7)", &at); err != nil {
		t.Fatal(err)
	}
	x.person(BrowserInput{Do: "press", X: at.X / float64(b.w), Y: at.Y / float64(b.h)})
	x.person(BrowserInput{Do: "type", Text: "hunter2"})
	if st := b.state(ctx); !st.Held || st.Focus != "secret" || st.Height <= st.Width {
		t.Errorf("%+v", st)
	}

	// The task waits as long as the person has it.
	done := make(chan string, 1)
	go func() { out, bad := x.do(core.Browse, core.BrowseInput{}); done <- out + bad }()
	select {
	case out := <-done:
		t.Fatalf("it did not wait: %s", out)
	case <-time.After(700 * time.Millisecond):
	}
	x.person(BrowserInput{Do: "give"})
	out := <-done
	has(t, out, `field "Password", filled, for your person only`)
	hasNot(t, out, "hunter2")
	if st := b.state(ctx); st.Held || st.Width != browserW {
		t.Errorf("%+v", st)
	}

	// Enter sends the form, and a window of the page is theirs to answer.
	x.person(BrowserInput{Do: "take"})
	x.person(BrowserInput{Do: "key", Text: "Enter"})
	for range 100 {
		if w.asked("POST /login p=hunter2") {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !w.asked("POST /login p=hunter2") {
		t.Errorf("%q", w.got)
	}
	x.person(BrowserInput{Do: "go", Text: w.URL + "/ask"})
	b.settle(ctx, 5*time.Second)
	if err := b.run(ctx, true, "zm.read()", nil); err != nil {
		t.Fatal(err)
	}
	b.run(ctx, true, "zm.place(1)", &at)
	x.person(BrowserInput{Do: "press", X: at.X / browserW, Y: at.Y / browserH})
	if st := b.state(ctx); st.Dialog == nil || st.Dialog.Text != "Delete everything?" {
		t.Fatalf("%+v", st.Dialog)
	}
	x.person(BrowserInput{Do: "yes"})
	for range 100 {
		if w.asked("GET /pressed") {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Errorf("%q", w.got)
}

func TestBrowserShotTabsAndDownload(t *testing.T) {
	w, x := newSite(t), newSurf(t)
	w.page["/dl"] = `<title>DL</title><a href="/file.txt" download>Get the file</a>`
	w.page["/file.txt"] = "hello download"
	out := x.see(core.BrowseInput{URL: w.URL + "/dl", Shot: true})
	has(t, out, "Screenshot saved:", "shot-")
	out = x.see(core.BrowseInput{URL: w.URL + "/list", NewTab: true})
	has(t, out, "Tabs (2", "Goods")
	out = x.see(core.BrowseInput{Tab: 1})
	has(t, out, "DL")
	// Pressing the download link lands the file in browser-files.
	out, bad := x.act(w.host(), core.BrowseStep{Do: "press", At: 1, Says: "Get the file"})
	if bad != "" {
		t.Fatal(bad)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		out = x.see(core.BrowseInput{})
		if strings.Contains(out, "file.txt") || time.Now().After(deadline) {
			break
		}
		time.Sleep(300 * time.Millisecond)
	}
	has(t, out, "browser-files", "file.txt")
	entries, _ := filepath.Glob(filepath.Join(x.s.work, "browser-files", "*", "file.txt"))
	if len(entries) != 1 {
		t.Fatalf("download not on disk: %v", entries)
	}
	if b, _ := os.ReadFile(entries[0]); !strings.Contains(string(b), "hello download") {
		t.Errorf("download content %q", b)
	}
}
