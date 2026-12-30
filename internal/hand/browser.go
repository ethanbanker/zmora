package hand

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"zmora/internal/core"
)

// The browsers of tasks. See docs/DISPLAY.md for what can go wrong and what stops it.

const (
	mostBrowsers = 2
	browserIdle  = 30 * time.Minute
	browserSpare = 5 * time.Minute  // unused for this long, it makes way for another
	browserCall  = 20 * time.Minute // with the time a person has it
	browserHeld  = 10 * time.Minute // how long a call waits for a person to give it back
	browserW     = 1100
	browserH     = 720
)

//go:embed page.js
var pageJS string

// browser is one open browser, of a task or of a conversation.
type browser struct {
	c       *chrome
	trusted bool       // its relay may reach this machine and the local network
	op      sync.Mutex // one call of the task at a time
	pic     sync.Mutex // one picture at a time

	mu     sync.Mutex
	tabs   []tab // the last one is looked at
	held   bool
	back   chan struct{} // closed when a person gives it back
	used   time.Time
	world  int    // where page.js is, or 0
	worldT string // the tab it is in
	dialog *Dialog
	dialT  string
	asked  []string // what the page asked in dialogs, since the last look
	files  string // workspace folder downloads and screenshots land in
	shot   []byte
	shotAt time.Time
	shotID string
	w, h   int
}

type tab struct{ target, session string }

// Dialog is a question of the page itself, which stops everything else on it.
type Dialog struct {
	Kind string `json:"kind"` // alert, confirm, prompt
	Text string `json:"text"`
}

// BrowserState is what somebody who watches gets.
type BrowserState struct {
	Open    bool    `json:"open"`
	Held    bool    `json:"held,omitempty"` // a person has it
	URL     string  `json:"url,omitempty"`
	Title   string  `json:"title,omitempty"`
	Picture string  `json:"picture,omitempty"` // changes when the picture does
	Focus   string  `json:"focus,omitempty"`   // field, or secret: what typing goes into
	Dialog  *Dialog `json:"dialog,omitempty"`
	Width   int     `json:"width,omitempty"`
	Height  int     `json:"height,omitempty"`
}

// BrowserInput is one thing a person does in it. None of it is written down.
type BrowserInput struct {
	Do   string  `json:"do"` // take, give, close, press, scroll, type, key, go, back, reload, yes, no
	X    float64 `json:"x"`  // from 0 to 1, as is Y
	Y    float64 `json:"y"`
	By   float64 `json:"by"`   // scroll: pixels
	Text string  `json:"text"` // type, go; the name of the key
	Tall bool    `json:"tall"` // take: for a phone
}

var errNoBrowser = errors.New("there is no open browser")

func (s *Server) browserOf(key string) *browser {
	s.browserMu.Lock()
	defer s.browserMu.Unlock()
	return s.browsers[key]
}

// browserFor is the open browser, or a new one. A browser whose trust
// differs from the call's is ended and made again: a sandboxed call must
// never inherit a trusted browser's reach, nor the other way round. The
// profile (sign-ins) is kept; the open page is not.
func (s *Server) browserFor(ctx context.Context, key string, trusted bool) (*browser, error) {
	s.browserMu.Lock()
	defer s.browserMu.Unlock()
	if b := s.browsers[key]; b != nil && b.trusted == trusted {
		return b, nil
	} else if b != nil {
		delete(s.browsers, key)
		b.c.end()
	}
	if len(s.browsers) >= mostBrowsers {
		s.makeRoom()
	}
	if len(s.browsers) >= mostBrowsers {
		return nil, fmt.Errorf("%d browsers are open already, which is the most this machine runs at once. Try again later, or do without", len(s.browsers))
	}
	sum := sha256.Sum256([]byte(key))
	id := hex.EncodeToString(sum[:8])
	files := filepath.Join(s.work, "browser-files", id)
	if err := os.MkdirAll(files, 0o755); err != nil {
		return nil, err
	}
	b := &browser{used: time.Now(), w: browserW, h: browserH, trusted: trusted, files: files}
	c, err := startChrome(s.opt.Browser, filepath.Join(s.state, "browser-profiles", id), files, s, b.event, trusted)
	if err != nil {
		return nil, fmt.Errorf("the browser did not start: %w", err)
	}
	b.c = c
	fail := func(err error) (*browser, error) {
		c.end()
		return nil, fmt.Errorf("the browser did not start: %w %s", err, c.why)
	}
	for _, x := range []struct {
		method string
		params any
	}{
		{"Browser.setDownloadBehavior", map[string]any{"behavior": "allow", "downloadPath": files, "eventsEnabled": true}},
		{"Target.setAutoAttach", map[string]any{"autoAttach": true, "waitForDebuggerOnStart": true, "flatten": true}},
	} {
		if err := c.call(ctx, "", x.method, x.params, nil); err != nil {
			return fail(err)
		}
	}
	for range 100 {
		if b.tab().session != "" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if b.tab().session == "" {
		return fail(errors.New("it shows no page"))
	}
	if err := b.size(ctx, browserW, browserH, false); err != nil {
		return fail(err)
	}
	if s.browsers == nil {
		s.browsers = map[string]*browser{}
	}
	s.browsers[key] = b
	go s.watchBrowser(key, b)
	return b, nil
}

// makeRoom ends the browser that was left alone the longest, if that is long enough.
// Needs browserMu.
func (s *Server) makeRoom() {
	var old string
	since := time.Now().Add(-browserSpare)
	for k, b := range s.browsers {
		b.mu.Lock()
		if !b.held && b.used.Before(since) && b.op.TryLock() {
			b.op.Unlock()
			old, since = k, b.used
		}
		b.mu.Unlock()
	}
	if b := s.browsers[old]; b != nil {
		delete(s.browsers, old)
		b.c.end()
	}
}

// watchBrowser forgets a browser that ended, and ends one that nobody uses.
func (s *Server) watchBrowser(key string, b *browser) {
	t := time.NewTicker(20 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-b.c.gone:
			s.browserMu.Lock()
			if s.browsers[key] == b {
				delete(s.browsers, key)
			}
			s.browserMu.Unlock()
			return
		case <-t.C:
			b.mu.Lock()
			idle := time.Since(b.used) > browserIdle
			b.mu.Unlock()
			if idle {
				b.c.end()
			}
		}
	}
}

func (s *Server) endBrowser(key string) {
	if b := s.browserOf(key); b != nil {
		b.c.end()
	}
}

// Close ends what the hand keeps running between calls.
func (s *Server) Close() { s.endBrowsers() }

func (s *Server) endBrowsers() {
	s.browserMu.Lock()
	open := s.browsers
	s.browsers = nil
	s.browserMu.Unlock()
	for _, b := range open {
		b.c.end()
	}
}

// event runs on the reader of the pipe, so it only sends and never waits.
func (b *browser) event(session, method string, params json.RawMessage) {
	switch method {
	case "Target.attachedToTarget":
		var p struct {
			SessionID  string
			TargetInfo struct{ TargetID, Type string }
		}
		if json.Unmarshal(params, &p) != nil {
			return
		}
		// It starts when it is told to, so that a new tab is set up before it loads.
		defer b.c.send(p.SessionID, "Runtime.runIfWaitingForDebugger", nil)
		if p.TargetInfo.Type != "page" {
			return
		}
		b.mu.Lock()
		b.tabs = append(b.tabs, tab{p.TargetInfo.TargetID, p.SessionID})
		w, h := b.w, b.h
		b.mu.Unlock()
		b.c.send(p.SessionID, "Page.enable", nil)
		b.c.send(p.SessionID, "Emulation.setDeviceMetricsOverride", metrics(w, h, w < h))
	case "Target.detachedFromTarget":
		var p struct{ SessionID string }
		json.Unmarshal(params, &p)
		b.mu.Lock()
		b.tabs = slices.DeleteFunc(b.tabs, func(t tab) bool { return t.session == p.SessionID })
		if b.dialT == p.SessionID {
			b.dialog = nil
		}
		b.mu.Unlock()
	case "Page.javascriptDialogOpening":
		var p struct{ Type, Message string }
		json.Unmarshal(params, &p)
		b.mu.Lock()
		defer b.mu.Unlock()
		if p.Type == "beforeunload" {
			b.c.send(session, "Page.handleJavaScriptDialog", map[string]any{"accept": true})
			return
		}
		if b.held {
			b.dialog, b.dialT = &Dialog{p.Type, clip(p.Message, 500)}, session
			return
		}
		// Nobody was asked about it, so the answer is no.
		b.asked = append(b.asked, clip(p.Message, 300))
		b.c.send(session, "Page.handleJavaScriptDialog", map[string]any{"accept": p.Type == "alert"})
	case "Page.javascriptDialogClosed":
		b.mu.Lock()
		b.dialog = nil
		b.mu.Unlock()
	}
}

func metrics(w, h int, phone bool) map[string]any {
	m := map[string]any{"width": w, "height": h, "deviceScaleFactor": 1, "mobile": false}
	if phone {
		m["deviceScaleFactor"] = 2
	}
	return m
}

func (b *browser) tab() tab {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.tabs) == 0 {
		return tab{}
	}
	return b.tabs[len(b.tabs)-1]
}

func (b *browser) size(ctx context.Context, w, h int, phone bool) error {
	b.mu.Lock()
	b.w, b.h = w, h
	b.mu.Unlock()
	return b.c.call(ctx, b.tab().session, "Emulation.setDeviceMetricsOverride", metrics(w, h, phone), nil)
}

// run calls page.js. Without fresh it fails when the page is another one than was read.
func (b *browser) run(ctx context.Context, fresh bool, expr string, into any) error {
	t := b.tab()
	if t.session == "" {
		return errors.New("the page was closed")
	}
	b.mu.Lock()
	world := b.world
	if b.worldT != t.session {
		world = 0
	}
	b.mu.Unlock()
	if world != 0 {
		err := b.eval(ctx, t.session, world, expr, into)
		if err == nil || !fresh || !strings.Contains(err.Error(), "context") {
			return err
		}
	} else if !fresh {
		return errors.New("Cannot find context")
	}
	var tree struct {
		FrameTree struct{ Frame struct{ ID string } }
	}
	if err := b.c.call(ctx, t.session, "Page.getFrameTree", nil, &tree); err != nil {
		return err
	}
	var made struct{ ExecutionContextID int }
	if err := b.c.call(ctx, t.session, "Page.createIsolatedWorld", map[string]any{"frameId": tree.FrameTree.Frame.ID, "worldName": "zmora"}, &made); err != nil {
		return err
	}
	if err := b.eval(ctx, t.session, made.ExecutionContextID, "globalThis.zm = "+strings.TrimSuffix(strings.TrimSpace(pageJS), ";")+"; 0", nil); err != nil {
		return err
	}
	b.mu.Lock()
	b.world, b.worldT = made.ExecutionContextID, t.session
	b.mu.Unlock()
	return b.eval(ctx, t.session, made.ExecutionContextID, expr, into)
}

func (b *browser) eval(ctx context.Context, session string, world int, expr string, into any) error {
	var r struct {
		Result           struct{ Value json.RawMessage }
		ExceptionDetails *struct {
			Text      string
			Exception struct{ Description string }
		}
	}
	if err := b.c.call(ctx, session, "Runtime.evaluate", map[string]any{"expression": expr, "contextId": world, "returnByValue": true, "timeout": 8000}, &r); err != nil {
		return err
	}
	if r.ExceptionDetails != nil {
		return errors.New(clip(r.ExceptionDetails.Text+" "+r.ExceptionDetails.Exception.Description, 300))
	}
	if into != nil && len(r.Result.Value) > 0 {
		return json.Unmarshal(r.Result.Value, into)
	}
	return nil
}

func js(v any) string { b, _ := json.Marshal(v); return string(b) }

// settle waits until a page has loaded and stopped changing, but not for long.
func (b *browser) settle(ctx context.Context, most time.Duration) {
	end := time.Now().Add(most)
	type calm struct {
		State string
		Size  int
		URL   string
	}
	var was calm
	same := 0
	for time.Now().Before(end) && ctx.Err() == nil {
		var now calm
		if err := b.run(ctx, true, "zm.calm()", &now); err == nil && now.State == "complete" && now == was {
			if same++; same >= 2 {
				return
			}
		} else {
			same = 0
		}
		was = now
		select {
		case <-ctx.Done():
		case <-time.After(150 * time.Millisecond):
		}
	}
}

var errHeld = errors.New("your person has taken over the browser and has not given it back. Use blocked and ask them to say when they are done")

// mine waits until no person has the browser.
func (b *browser) mine(ctx context.Context) error {
	b.mu.Lock()
	held, back := b.held, b.back
	b.used = time.Now()
	b.mu.Unlock()
	if !held {
		return nil
	}
	select {
	case <-back:
		b.settle(ctx, 3*time.Second)
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-b.c.gone:
		return errBrowserGone
	case <-time.After(browserHeld):
		return errHeld
	}
}

func (b *browser) isHeld() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.held
}

func webAddress(s string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(s))
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" || u.User != nil {
		return "", errors.New("that is not a plain http or https address")
	}
	return u.String(), nil
}

func (b *browser) open(ctx context.Context, to string) error {
	var nav struct{ ErrorText string }
	if err := b.c.call(ctx, b.tab().session, "Page.navigate", map[string]any{"url": to}, &nav); err != nil {
		return err
	}
	if nav.ErrorText != "" && nav.ErrorText != "net::ERR_ABORTED" {
		return fmt.Errorf("the page did not open (%s). The browser reaches public addresses only", strings.TrimPrefix(nav.ErrorText, "net::"))
	}
	return nil
}

// look writes the page as the model gets it.
func (b *browser) look(ctx context.Context, out io.Writer, links bool) error {
	var p struct {
		Title, URL, Text string
		Cut              bool
	}
	if err := b.run(ctx, true, "zm.read("+js(links)+")", &p); err != nil {
		return err
	}
	b.mu.Lock()
	asked := b.asked
	b.asked = nil
	b.mu.Unlock()
	fmt.Fprintf(out, "%s\n%s\n\n", p.Title, p.URL)
	for _, a := range asked {
		fmt.Fprintf(out, "(The page asked in a window: %q. The answer was no; only your person can say yes, after taking over.)\n", a)
	}
	io.WriteString(out, strings.ToValidUTF8(p.Text, "\uFFFD"))
	if p.Text == "" {
		io.WriteString(out, "(There is nothing to read on this page. It may be all pictures, or want a person.)")
	}
	if p.Cut {
		io.WriteString(out, "\n(The page goes on; this is the start.)")
	}
	io.WriteString(out, "\n")
	return nil
}

func (s *Server) browse(req Request) (runner, time.Duration, error) {
	if s.opt.Browser == "" {
		return nil, 0, errors.New("this machine has no browser")
	}
	key := req.Browser
	if key == "" {
		key = req.Task
	}
	if !taskRE.MatchString(key) {
		return nil, 0, errors.New("a browser needs a task")
	}
	if req.Tool == core.BrowseAct {
		in, err := core.ReadSteps(req.Input)
		if err != nil {
			return nil, 0, err
		}
		return func(ctx context.Context, out io.Writer, _ func() bool) result {
			return s.act(ctx, key, req.Trusted, in, out)
		}, browserCall, nil
	}
	var in core.BrowseInput
	if err := json.Unmarshal(req.Input, &in); err != nil {
		return nil, 0, err
	}
	if in.URL != "" {
		u, err := webAddress(in.URL)
		if err != nil {
			return nil, 0, err
		}
		in.URL = u
	}
	return func(ctx context.Context, out io.Writer, _ func() bool) result {
		if err := s.goLook(ctx, key, req.Trusted, in, out); err != nil {
			return result{code: 1, err: err.Error()}
		}
		return result{}
	}, browserCall, nil
}

func (s *Server) goLook(ctx context.Context, key string, trusted bool, in core.BrowseInput, out io.Writer) error {
	var b *browser
	if in.URL == "" {
		if b = s.browserOf(key); b == nil || b.trusted != trusted {
			return errors.New("no page is open. Give a url")
		}
	} else {
		var err error
		if b, err = s.browserFor(ctx, key, trusted); err != nil {
			return err
		}
	}
	b.op.Lock()
	defer b.op.Unlock()
	if err := b.mine(ctx); err != nil {
		return err
	}
	if in.Tab > 0 {
		if err := b.switchTab(in.Tab); err != nil {
			return err
		}
	}
	if in.NewTab && in.URL != "" {
		if err := b.newTab(ctx, in.URL); err != nil {
			return err
		}
		in.URL = ""
	}
	to := in.URL
	if to == "" && in.Link != 0 {
		if err := b.run(ctx, false, "zm.link("+js(in.Link)+")", &to); err != nil {
			return errors.New("the page is another one than you saw. Use browse without anything to see it")
		}
		if to == "" {
			return fmt.Errorf("%d is not a link on this page. To press a button use %s", in.Link, core.BrowseAct)
		}
		var err error
		if to, err = webAddress(to); err != nil {
			return fmt.Errorf("link %d does not lead to a page. Use %s to press it", in.Link, core.BrowseAct)
		}
	}
	if to != "" {
		if err := b.open(ctx, to); err != nil {
			return err
		}
	}
	b.settle(ctx, 12*time.Second)
	if in.Scroll != 0 {
		b.run(ctx, true, "window.scrollBy(0,"+js(in.Scroll)+")", nil)
		time.Sleep(300 * time.Millisecond)
		b.settle(ctx, 5*time.Second)
	}
	if in.More {
		if err := b.run(ctx, true, "zm.end()", nil); err != nil {
			return err
		}
		time.Sleep(400 * time.Millisecond)
		b.settle(ctx, 5*time.Second)
	}
	if err := b.look(ctx, out, in.Links); err != nil {
		return err
	}
	b.footer(ctx, out, in.Shot)
	return nil
}

// switchTab makes tab n (1-based, as listed) the looked-at tab.
func (b *browser) switchTab(n int) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if n < 1 || n > len(b.tabs) {
		return fmt.Errorf("there is no tab %d; %d open", n, len(b.tabs))
	}
	t := b.tabs[n-1]
	b.tabs = append(slices.Delete(b.tabs, n-1, n), t)
	return nil
}

func (b *browser) newTab(ctx context.Context, to string) error {
	var made struct{ TargetID string }
	if err := b.c.call(ctx, "", "Target.createTarget", map[string]any{"url": to}, &made); err != nil {
		return err
	}
	for range 100 {
		if b.tab().target == made.TargetID {
			return nil
		}
		time.Sleep(20 * time.Millisecond)
	}
	return errors.New("the new tab did not open")
}

// footer lists tabs, downloads, and a screenshot when asked, so the model can
// relay them into chat as files.
func (b *browser) footer(ctx context.Context, out io.Writer, shot bool) {
	b.mu.Lock()
	tabs := append([]tab(nil), b.tabs...)
	b.mu.Unlock()
	if len(tabs) > 1 {
		fmt.Fprintf(out, "\nTabs (%d; tab: N switches, the last is current):\n", len(tabs))
		for i, t := range tabs {
			var info struct {
				TargetInfo struct{ Title, URL string }
			}
			b.c.call(ctx, "", "Target.getTargetInfo", map[string]any{"targetId": t.target}, &info)
			fmt.Fprintf(out, "%d. %s %s\n", i+1, clip(info.TargetInfo.Title, 80), clip(info.TargetInfo.URL, 120))
		}
	}
	if entries, err := os.ReadDir(b.files); err == nil && len(entries) > 0 {
		names := []string{}
		for _, e := range entries {
			if !e.IsDir() && !strings.HasSuffix(e.Name(), ".crdownload") {
				names = append(names, e.Name())
			}
		}
		if len(names) > 0 {
			fmt.Fprintf(out, "\nFiles in %s (downloads and screenshots; show them to your person as files): %s\n", b.files, strings.Join(names, ", "))
		}
	}
	if shot {
		var pic struct{ Data string }
		if b.c.call(ctx, b.tab().session, "Page.captureScreenshot", map[string]any{"format": "jpeg", "quality": 80}, &pic) == nil {
			if img, err := base64.StdEncoding.DecodeString(pic.Data); err == nil {
				name := "shot-" + time.Now().Format("20060102-150405") + ".jpg"
				if os.WriteFile(filepath.Join(b.files, name), img, 0o644) == nil {
					fmt.Fprintf(out, "\nScreenshot saved: %s — include it in your answer files so it shows in chat.\n", filepath.Join(b.files, name))
				}
			}
		}
	}
}

func (s *Server) act(ctx context.Context, key string, trusted bool, in core.BrowseSteps, out io.Writer) result {
	no := func(err error) result { return result{code: 1, err: "nothing was done: " + err.Error()} }
	b := s.browserOf(key)
	if b == nil || b.trusted != trusted {
		return no(errors.New("the browser is not open any more. Open the page again and look at it first"))
	}
	b.op.Lock()
	defer b.op.Unlock()
	if err := b.mine(ctx); err != nil {
		return no(err)
	}
	// is says why a step cannot be done, or "".
	is := func(st core.BrowseStep) string {
		var why string
		if err := b.run(ctx, false, "zm.is("+js(st)+")", &why); err != nil {
			return "cannot be found, because this is not the page you looked at"
		}
		if why != "" {
			return why
		}
		var now struct{ URL string }
		if b.run(ctx, false, "zm.calm()", &now) != nil {
			return "cannot be found, because this is not the page you looked at"
		}
		if u, err := url.Parse(now.URL); err != nil || !strings.EqualFold(u.Host, in.Site) {
			return "is on another site now: " + clip(now.URL, 120)
		}
		return ""
	}
	for i, st := range in.Steps {
		if why := is(st); why != "" {
			return no(fmt.Errorf("step %d: %d %s. Use browse to see the page", i+1, st.At, why))
		}
	}
	for i, st := range in.Steps {
		err := func() error {
			if b.isHeld() {
				return errors.New("your person took over the browser")
			}
			if i > 0 {
				if why := is(st); why != "" {
					return fmt.Errorf("%d %s", st.At, why)
				}
			}
			return b.step(ctx, st)
		}()
		if errors.Is(err, errBrowserGone) || errors.Is(err, context.DeadlineExceeded) {
			return result{code: -1, lost: true, err: fmt.Sprintf("the browser ended during step %d, so it may have been done", i+1)}
		}
		if err != nil {
			unsure := errors.Is(err, errNoAnswer)
			if i == 0 && !unsure {
				return no(err)
			}
			b.settle(ctx, 5*time.Second)
			b.look(ctx, out, false)
			if unsure {
				return result{code: 1, err: fmt.Sprintf("the page stopped answering during step %d, so that step may or may not have been done. Look at the page before you try again", i+1)}
			}
			return result{code: 1, err: fmt.Sprintf("steps 1 to %d were done, step %d was not: %v. The page as it is now is above", i, i+1, err)}
		}
		time.Sleep(150 * time.Millisecond)
	}
	b.settle(ctx, 12*time.Second)
	fmt.Fprintf(out, "Done: %d of %d. The page now:\n\n", len(in.Steps), len(in.Steps))
	if err := b.look(ctx, out, false); err != nil {
		fmt.Fprintf(out, "(It could not be read: %v)\n", err)
	}
	return result{}
}

func (b *browser) step(ctx context.Context, st core.BrowseStep) error {
	switch st.Do {
	case "press":
		var at struct {
			X, Y float64
			Over string
		}
		if err := b.run(ctx, false, "zm.place("+js(st.At)+")", &at); err != nil {
			return err
		}
		if at.Over != "" {
			return fmt.Errorf("something lies over %q, so it was not pressed", st.Says)
		}
		return b.press(ctx, at.X, at.Y)
	case "type":
		var ok bool
		if err := b.run(ctx, false, "zm.clear("+js(st.At)+")", &ok); err != nil {
			return err
		} else if !ok {
			return fmt.Errorf("%q does not take text", st.Says)
		}
		if st.Text == "" {
			return b.key(ctx, "Delete")
		}
		return b.c.call(ctx, b.tab().session, "Input.insertText", map[string]any{"text": st.Text}, nil)
	case "choose":
		return b.run(ctx, false, "zm.choose("+js(st.At)+","+js(st.Text)+")", nil)
	case "enter":
		var ok bool
		if err := b.run(ctx, false, "zm.enter("+js(st.At)+")", &ok); err != nil {
			return err
		} else if !ok {
			return fmt.Errorf("%q does not take keys", st.Says)
		}
		return b.key(ctx, "Enter")
	}
	return errors.New("unknown step")
}

func (b *browser) press(ctx context.Context, x, y float64) error {
	for _, t := range []string{"mouseMoved", "mousePressed", "mouseReleased"} {
		p := map[string]any{"type": t, "x": x, "y": y}
		if t != "mouseMoved" {
			p["button"], p["clickCount"] = "left", 1
		}
		if err := b.input(ctx, "Input.dispatchMouseEvent", p); err != nil {
			return err
		}
	}
	return nil
}

// input does not wait for an answer that a window of the page holds up.
func (b *browser) input(ctx context.Context, method string, p any) error {
	on := b.tab().session
	ch, _, err := b.c.send(on, method, p)
	if err != nil {
		return err
	}
	t := time.NewTicker(50 * time.Millisecond)
	defer t.Stop()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); {
		select {
		case m := <-ch:
			if m.Error != nil {
				return errors.New(m.Error.Message)
			}
			return nil
		case <-b.c.gone:
			return errBrowserGone
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
			b.mu.Lock()
			d := b.dialog != nil
			b.mu.Unlock()
			// Nor one that never comes, because it opened another tab or closed this one.
			if d || b.tab().session != on {
				return nil
			}
		}
	}
	return errNoAnswer
}

var errNoAnswer = errors.New("the page does not answer")

var browserKeys = map[string]struct {
	code int
	text string
}{"Enter": {13, "\r"}, "Tab": {9, ""}, "Backspace": {8, ""}, "Delete": {46, ""}, "Escape": {27, ""}, "ArrowLeft": {37, ""}, "ArrowUp": {38, ""},
	"ArrowRight": {39, ""}, "ArrowDown": {40, ""}, "PageUp": {33, ""}, "PageDown": {34, ""}, "Home": {36, ""}, "End": {35, ""}}

func (b *browser) key(ctx context.Context, name string) error {
	k, ok := browserKeys[name]
	if !ok {
		return errors.New("no such key")
	}
	for _, t := range []string{"keyDown", "keyUp"} {
		p := map[string]any{"type": t, "key": name, "code": name, "windowsVirtualKeyCode": k.code}
		if t == "keyDown" && k.text != "" {
			p["text"] = k.text
		} else if t == "keyDown" {
			p["type"] = "rawKeyDown"
		}
		if err := b.input(ctx, "Input.dispatchKeyEvent", p); err != nil {
			return err
		}
	}
	return nil
}

// state is for whoever watches. Pictures are taken only while somebody asks.
func (b *browser) state(ctx context.Context) BrowserState {
	b.pic.Lock()
	defer b.pic.Unlock()
	t := b.tab()
	b.mu.Lock()
	st := BrowserState{Open: true, Held: b.held, Dialog: b.dialog, Width: b.w, Height: b.h, Picture: b.shotID}
	fresh := time.Since(b.shotAt) < 200*time.Millisecond
	b.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	if st.Dialog != nil || t.session == "" {
		return st
	}
	var info struct {
		TargetInfo struct{ Title, URL string }
	}
	if b.c.call(ctx, "", "Target.getTargetInfo", map[string]any{"targetId": t.target}, &info) == nil {
		st.URL, st.Title = info.TargetInfo.URL, clip(info.TargetInfo.Title, 200)
	}
	if st.Held {
		b.run(ctx, true, "zm.focus()", &st.Focus)
	}
	if fresh {
		return st
	}
	var shot struct{ Data string }
	if b.c.call(ctx, t.session, "Page.captureScreenshot", map[string]any{"format": "jpeg", "quality": 62, "optimizeForSpeed": true}, &shot) != nil {
		return st
	}
	img, err := base64.StdEncoding.DecodeString(shot.Data)
	if err != nil {
		return st
	}
	sum := sha256.Sum256(img)
	st.Picture = hex.EncodeToString(sum[:8])
	b.mu.Lock()
	b.shot, b.shotAt, b.shotID = img, time.Now(), st.Picture
	b.mu.Unlock()
	return st
}

var errNotHeld = errors.New("take over the browser first")

// person does what a person asks.
func (b *browser) person(ctx context.Context, in BrowserInput) error {
	b.mu.Lock()
	b.used = time.Now()
	held, dialog, dialT, w, h := b.held, b.dialog, b.dialT, b.w, b.h
	b.mu.Unlock()
	switch in.Do {
	case "take":
		b.mu.Lock()
		if !b.held {
			b.held, b.back = true, make(chan struct{})
		}
		b.mu.Unlock()
		if in.Tall {
			return b.size(ctx, 412, 720, true)
		}
		return b.size(ctx, browserW, browserH, false)
	case "give":
		if !held {
			return nil
		}
		if dialog != nil {
			b.c.send(dialT, "Page.handleJavaScriptDialog", map[string]any{"accept": false})
		}
		err := b.size(ctx, browserW, browserH, false)
		b.mu.Lock()
		if b.held {
			b.held = false
			close(b.back)
		}
		b.mu.Unlock()
		return err
	}
	if !held {
		return errNotHeld
	}
	x, y := min(max(in.X, 0), 1)*float64(w), min(max(in.Y, 0), 1)*float64(h)
	switch in.Do {
	case "yes", "no":
		if dialog == nil {
			return nil
		}
		_, _, err := b.c.send(dialT, "Page.handleJavaScriptDialog", map[string]any{"accept": in.Do == "yes", "promptText": in.Text})
		return err
	case "press":
		return b.press(ctx, x, y)
	case "scroll":
		return b.input(ctx, "Input.dispatchMouseEvent", map[string]any{"type": "mouseWheel", "x": x, "y": y, "deltaX": 0, "deltaY": min(max(in.By, -3000), 3000)})
	case "type":
		if len(in.Text) > 20000 || !utf8.ValidString(in.Text) {
			return errors.New("that is too long")
		}
		return b.input(ctx, "Input.insertText", map[string]any{"text": in.Text})
	case "key":
		return b.key(ctx, in.Text)
	case "go":
		to := strings.TrimSpace(in.Text)
		if !strings.Contains(to, "://") {
			to = "https://" + to
		}
		to, err := webAddress(to)
		if err != nil {
			return err
		}
		return b.open(ctx, to)
	case "reload":
		return b.c.call(ctx, b.tab().session, "Page.reload", nil, nil)
	case "back":
		var hist struct {
			CurrentIndex int
			Entries      []struct{ ID int }
		}
		if err := b.c.call(ctx, b.tab().session, "Page.getNavigationHistory", nil, &hist); err != nil {
			return err
		}
		if hist.CurrentIndex < 2 || hist.CurrentIndex >= len(hist.Entries) { // the first is the empty page it starts with
			return nil
		}
		return b.c.call(ctx, b.tab().session, "Page.navigateToHistoryEntry", map[string]any{"entryId": hist.Entries[hist.CurrentIndex-1].ID}, nil)
	}
	return errors.New("no such action")
}

func (s *Server) browserRoutes(mux *http.ServeMux) {
	key := func(w http.ResponseWriter, r *http.Request) (string, *browser) {
		k := r.PathValue("key")
		if !taskRE.MatchString(k) {
			reply(w, 400, map[string]string{"error": "bad browser id"})
			return "", nil
		}
		b := s.browserOf(k)
		if b == nil {
			reply(w, 200, BrowserState{})
		}
		return k, b
	}
	mux.HandleFunc("GET /browsers/{key}", func(w http.ResponseWriter, r *http.Request) {
		if _, b := key(w, r); b != nil {
			reply(w, 200, b.state(r.Context()))
		}
	})
	mux.HandleFunc("GET /browsers/{key}/picture", func(w http.ResponseWriter, r *http.Request) {
		if _, b := key(w, r); b != nil {
			b.mu.Lock()
			img := b.shot
			b.mu.Unlock()
			reply(w, 200, map[string][]byte{"picture": img})
		}
	})
	mux.HandleFunc("POST /browsers/{key}", func(w http.ResponseWriter, r *http.Request) {
		var in BrowserInput
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<17)).Decode(&in); err != nil {
			reply(w, 400, map[string]string{"error": "that could not be read"})
			return
		}
		k, b := key(w, r)
		if b == nil {
			return
		}
		if in.Do == "close" {
			s.endBrowser(k)
			reply(w, 200, BrowserState{})
			return
		}
		if err := b.person(r.Context(), in); err != nil {
			reply(w, 409, map[string]string{"error": err.Error()})
			return
		}
		reply(w, 200, BrowserState{Open: true, Held: b.isHeld()})
	})
}

// Browser is what a browser shows now.
func (c *Client) Browser(ctx context.Context, key string) (st BrowserState, err error) {
	err = c.do(ctx, "GET", "/browsers/"+key, nil, &st)
	return st, err
}

// UseBrowser does what a person asks of a browser.
func (c *Client) UseBrowser(ctx context.Context, key string, in BrowserInput) (st BrowserState, err error) {
	err = c.do(ctx, "POST", "/browsers/"+key, in, &st)
	return st, err
}

// BrowserPicture is the last picture that Browser spoke of, a JPEG.
func (c *Client) BrowserPicture(ctx context.Context, key string) ([]byte, error) {
	var out struct{ Picture []byte }
	err := c.do(ctx, "GET", "/browsers/"+key+"/picture", nil, &out)
	return out.Picture, err
}
