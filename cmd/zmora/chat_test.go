package main

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"zmora/internal/core"
	"zmora/internal/fake"
)

func answer(text string, files ...string) fake.Turn {
	t := finish(files...)
	t.Action.Summary = text
	return t
}

// said posts a message as the page does, in the conversation of in if it is not nil,
// and returns the task it became.
func (p *person) said(in *core.Task, text string, kv ...string) core.Task {
	p.r.t.Helper()
	was := map[string]bool{}
	var all []core.Task
	call(p.r.data, "GET", "/tasks", nil, &all)
	for _, x := range all {
		was[x.ID] = true
	}
	if in != nil {
		kv = append(kv, "in", in.ID)
	}
	p.must("/say", append(kv, "text", text)...)
	call(p.r.data, "GET", "/tasks", nil, &all)
	for _, x := range all {
		if !was[x.ID] {
			return x
		}
	}
	p.r.t.Fatal("nothing was started")
	return core.Task{}
}

func TestAConversation(t *testing.T) {
	r := newPhase2(t)
	p := r.signIn()
	// What is said goes to the model as it is. Here it is a script, with the words
	// that matter inside.
	first := r.settled(p.said(nil, turnsJSON(fake.Turn{Action: shell("echo '- tent' > list.md")}, answer("**Saved** it. <b>bold</b> [here](javascript:alert)", "list.md")), "files", "1").ID)
	if first.State != core.StateDone || !first.Spec.Chat {
		t.Fatalf("%s %s %v", first.State, first.Detail, first.Refused)
	}
	page := p.get("/c/" + first.ID)
	for _, want := range []string{"<b>Saved</b>", "&lt;b&gt;bold", `href="/tasks/` + first.ID + `/files/0"`} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks %s", want)
		}
	}
	if strings.Contains(page, `href="javascript`) {
		t.Error("an answer made a link that runs something")
	}
	p.must("/setup/skip")
	if home := p.get("/"); !strings.Contains(home, "/c/"+first.ID) {
		t.Error("the front page does not list it")
	}
	if file := words(p.get("/tasks/" + first.ID + "/files/0")); !strings.Contains(file, "tent") {
		t.Errorf("the file does not open: %s", file)
	}

	// The next message knows what was said and made before, and is in the same place.
	second := r.settled(p.said(&first, turnsJSON(answer("Two things now.")), "files", "1").ID)
	for _, want := range []string{"YOU ANSWERED: **Saved** it.", "FILES YOU MADE: list.md"} {
		if !strings.Contains(second.Spec.Brief, want) {
			t.Errorf("the second message does not know %q", want)
		}
	}
	third := r.settled(p.said(&first, turnsJSON(answer("Three."))).ID)
	if n := strings.Count(third.Spec.Brief, "YOU ANSWERED:"); n != 2 {
		t.Errorf("the third message knows %d answers", n)
	}
	page = p.get("/c/" + first.ID)
	if !strings.Contains(page, "Two things now.") || !strings.Contains(page, "Three.") || strings.Contains(words(page), "YOU ANSWERED") {
		t.Errorf("the conversation is not shown as one: %s", words(page))
	}
}

func TestAQuestionInAConversation(t *testing.T) {
	r := newPhase2(t)
	p := r.signIn()
	script, _ := json.Marshal(fake.Script{Turns: []fake.Turn{{Action: core.Action{Kind: core.ActBlocked, Reason: "Which colour?"}}, answer("Green it is.")}})
	x := p.said(nil, string(script))
	r.until(10e9, "the question", func() bool { return strings.Contains(p.get("/c/"+x.ID), "Which colour?") })
	if home := words(p.get("/")); strings.Contains(home, "Waiting for you It has a question") && !strings.Contains(home, "Needs you") {
		t.Error("the front page does not say that it needs an answer")
	}
	p.must("/say", "in", x.ID, "text", "Dark green")
	x = r.settled(x.ID)
	if x.State != core.StateDone || r.count("", core.EvTaskCreated) != 1 {
		t.Fatalf("the answer did not go to the question: %s, %d tasks", x.State, r.count("", core.EvTaskCreated))
	}
	page := words(p.get("/c/" + x.ID))
	at := 0
	for _, want := range []string{"Which colour?", "Dark green", "Green it is."} {
		i := strings.Index(page[at:], want)
		if i < 0 {
			t.Fatalf("%q is not where it was said: %s", want, page)
		}
		at += i
	}
}

// While something waits for a yes, the next message is not taken, and not lost either.
func TestAYesInAConversation(t *testing.T) {
	r := newPhase2(t)
	p := r.signIn()
	send := fake.Turn{Action: core.Action{Kind: core.ActTool, Tool: "network_shell", Input: json.RawMessage(`{"command":"echo out > sent.txt # https://shop.example/buy"}`)}}
	x := p.said(nil, turnsJSON(send, answer("Sent.")), "files", "1", "send", "1")
	r.waiting(x.ID)
	page := p.get("/c/" + x.ID)
	if !strings.Contains(page, `name="from" value="chat"`) || !strings.Contains(words(page), "Let this command reach shop.example?") {
		t.Errorf("the question is not in the conversation: %s", words(page))
	}
	if strings.Contains(words(page), "Ran a command") {
		t.Error("it says that it ran")
	}
	code, page := p.post("/say", url.Values{"in": {x.ID}, "text": {"and one more thing"}})
	if code != 409 || !strings.Contains(page, "and one more thing</textarea>") || !strings.Contains(words(page), "Answer that first") {
		t.Errorf("%d: %s", code, words(page))
	}
	if r.count("", core.EvTaskCreated) != 1 {
		t.Error("a second task was started")
	}
	if code, _ := p.press(x.ID, core.Approve, nil); code != 200 {
		t.Fatal(code)
	}
	if x = r.settled(x.ID); x.State != core.StateDone {
		t.Fatal(x.State, x.Detail)
	}
}

func TestConversationsArePrivate(t *testing.T) {
	r := newPhase2(t)
	ada := r.signIn()
	bens := tokenRE.FindString(words(ada.must("/people", "name", "Ben", "owner", "false")))
	x := r.settled(ada.said(nil, turnsJSON(fake.Turn{Action: shell("echo ADA-SECRET > diary")}, answer("ADA-ANSWER", "diary")), "files", "1").ID)
	ben := r.signIn().browser(bens)
	for _, path := range []string{"/c/" + x.ID, "/tasks/" + x.ID + "/files/0", "/tasks/" + x.ID + "/files/0?download"} {
		code, page := ben.post(path, nil)
		if code == 200 || strings.Contains(page, "ADA-") {
			t.Errorf("POST %s: %d", path, code)
		}
		if resp, err := ben.c.Get(ben.base + path); err != nil || resp.StatusCode != 404 {
			t.Errorf("%s: %v %v", path, resp, err)
		}
	}
	if code, _ := ben.post("/say", url.Values{"in": {x.ID}, "text": {turnsJSON(answer("x"))}}); code == 200 {
		t.Error("he spoke in her conversation")
	}
	if strings.Contains(ben.get("/"), "ADA-") || strings.Contains(ben.get("/"), x.ID) {
		t.Error("her conversation is on his front page")
	}
}

// A file named in an answer is opened through the hand, so a link that leaves the
// work folder does not open what is behind it.
func TestAFileOfAnAnswerStaysInside(t *testing.T) {
	r := newPhase2(t)
	p := r.signIn()
	os.WriteFile(r.dir()+"/outside", []byte("OUTSIDE-SECRET"), 0o644)
	x := r.settled(p.said(nil, turnsJSON(fake.Turn{Action: shell("echo ok > a")}, answer("Here.", "a")), "files", "1").ID)
	if x.State != core.StateDone {
		t.Fatal(x.State, x.Detail)
	}
	os.Remove(r.work + "/a")
	if err := os.Symlink(r.dir()+"/outside", r.work+"/a"); err != nil {
		t.Fatal(err)
	}
	resp, err := p.c.Get(p.base + "/tasks/" + x.ID + "/files/0")
	if err != nil || resp.StatusCode != 404 {
		t.Errorf("%v %v", resp, err)
	}
}

// Whoever asks in the chat for helpers gets them. A conversation works on its own copy
// of the files, and for a while that kept every one of them from handing work on.
func TestAConversationHasHelpers(t *testing.T) {
	r := newPhase2(t)
	p := r.signIn()
	x := r.settled(p.said(nil, turnsJSON(
		fake.Turn{Action: shell("echo mine > mine.txt; echo parent >> both.txt")},
		delegateTo(writes("bread.txt", "0"), writes("basil.txt", "0")),
		fake.Turn{Action: shell("cat bread.txt basil.txt mine.txt")},
		answer("Three files.", "bread.txt", "basil.txt", "mine.txt")), "files", "1").ID)
	if x.State != core.StateDone || len(x.Steps) != 4 || len(x.Steps[1].Returned) != 2 {
		t.Fatalf("%s %s: %d steps", x.State, x.Detail, len(x.Steps))
	}
	if out := x.Steps[2].Call.Result.Output; strings.TrimSpace(out) != "x\nx\nmine" {
		t.Errorf("it does not see what its helpers wrote: %q", out)
	}
	for _, f := range []string{"bread.txt", "basil.txt", "mine.txt", "both.txt"} {
		if b, err := os.ReadFile(r.work + "/" + f); err != nil || len(b) == 0 {
			t.Errorf("%s did not arrive: %v", f, err)
		}
	}
	// One of several attempts still may not: what its helpers did would stay.
	kid := x
	kid.Spec.ParentID = "t_other"
	if core.ToolProblem(x, "delegate") != "" || core.ToolProblem(kid, "delegate") == "" {
		t.Error("the wrong ones may delegate")
	}
}

// An open conversation may touch every file. Seen live: one that waited for an answer kept
// the helpers of all the others from writing anything.
func TestConversationsDoNotKeepEachOtherOut(t *testing.T) {
	r := newPhase2(t)
	p := r.signIn()
	open := p.said(nil, turnsJSON(fake.Turn{Action: shell("echo open > shared.txt; sleep 5")}, answer("Done.", "shared.txt")), "files", "1")
	r.until(10*time.Second, "the first to work", func() bool { return r.count(open.ID, core.EvToolStarted) > 0 })
	x := r.settled(p.said(nil, turnsJSON(delegateTo(writes("bread.txt", "0"), writes("basil.txt", "0")), answer("Two files.", "bread.txt", "basil.txt")), "files", "1").ID)
	if x.State != core.StateDone || r.count(x.ID, core.EvGateRefused) != 0 || len(x.Steps[0].Returned) != 2 || x.Steps[0].Returned[1].State != core.StateDone {
		t.Fatalf("%s %s %+v", x.State, x.Detail, x.Steps[0])
	}
	// And somebody can be talked to while a helper is at work, but a file that is being
	// written is not replaced under the one who writes it.
	slow := r.must(writes("shared.txt", "7"))
	r.settled(slow)
	x = r.settled(open.ID)
	told := ""
	for _, s := range x.Steps {
		if s.Call != nil && s.Call.Verify && s.Call.Result != nil {
			told += s.Call.Result.Output
		}
	}
	if b, _ := os.ReadFile(r.work + "/shared.txt"); !strings.Contains(told, "writing right now: shared.txt") || string(b) != "x\n" {
		t.Errorf("a copy was kept over a file that was being written: %q, %q", told, b)
	}
}

// A page that a task made can be looked at, shut in: only inside the page made for it,
// with a policy that keeps it from the sign-in and from the network.
func TestAMadePageIsShownShutIn(t *testing.T) {
	r := newPhase2(t)
	p := r.signIn()
	x := r.settled(p.said(nil, turnsJSON(fake.Turn{Action: shell("echo '<h1>Hi</h1><script>1</script>' > a.html; echo hi > b.txt")}, answer("Here.", "a.html", "b.txt")), "files", "1").ID)
	at := p.base + "/tasks/" + x.ID + "/files/"
	get := func(url, dest, site string) *http.Response {
		req, _ := http.NewRequest("GET", url, nil)
		req.Header.Set("Sec-Fetch-Dest", dest)
		req.Header.Set("Sec-Fetch-Site", site)
		c := *p.c
		c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp
	}
	if page := p.get("/tasks/" + x.ID + "/files/0"); !strings.Contains(page, `sandbox="allow-scripts"`) || !strings.Contains(page, "&lt;h1&gt;") || strings.Contains(page, "<h1>Hi") {
		t.Error("the page around it is wrong")
	}
	in := get(at+"0?look", "iframe", "same-origin")
	if csp := in.Header.Get("Content-Security-Policy"); in.StatusCode != 200 || !strings.HasPrefix(csp, "sandbox allow-scripts; default-src 'none'") || strings.Contains(csp, "allow-same-origin") {
		t.Errorf("%d %q", in.StatusCode, csp)
	}
	for _, c := range [][2]string{{"document", "same-origin"}, {"document", "none"}, {"iframe", "cross-site"}, {"", ""}} {
		if got := get(at+"0?look", c[0], c[1]); got.StatusCode != 303 {
			t.Errorf("%v: opened by itself, %d", c, got.StatusCode)
		}
	}
	if got := get(at+"1?look", "iframe", "same-origin"); strings.Contains(got.Header.Get("Content-Security-Policy"), "allow-scripts") {
		t.Error("a text file is run as a page")
	}
}
