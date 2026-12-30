package main

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"zmora/internal/core"
	"zmora/internal/fake"
)

// started posts a form that starts a task and returns the task when it settled.
func (p *person) started(kv ...string) core.Task {
	p.r.t.Helper()
	var before, after []core.Task
	call(p.r.data, "GET", "/tasks", nil, &before)
	p.must("/tasks", kv...)
	call(p.r.data, "GET", "/tasks", nil, &after)
	for _, x := range after {
		if x.Spec.ParentID == "" && !slices.ContainsFunc(before, func(y core.Task) bool { return x.ID == y.ID }) {
			return p.r.settled(x.ID)
		}
	}
	p.r.t.Fatal("nothing was started")
	return core.Task{}
}

func turnsJSON(turns ...fake.Turn) string {
	b, _ := json.Marshal(fake.Script{Turns: turns})
	return string(b)
}

// What a person ticks in the browser is what the task may do, and nothing else.
func TestTheFormGrantsWhatIsTicked(t *testing.T) {
	r := newPhase2(t)
	p := r.signIn()
	page := p.get("/schedules") // the same boxes; the board hides its form until there is a provider
	for _, name := range []string{"files", "web", "send"} {
		if !strings.Contains(page, `type="checkbox" name="`+name+`" value="1">`) {
			t.Errorf("the form does not offer %s, or it is ticked already", name)
		}
	}

	makes := []fake.Turn{{Action: shell("echo hello > made")}, finish()}
	x := p.started("brief", turnsJSON(makes...), "tier", "worker", "scope", ".")
	if _, err := os.Stat(r.work + "/made"); err == nil || x.State != core.StateDone || len(x.Refused) != 1 {
		t.Fatalf("not allowed to change files: %s, refused %v, %v", x.State, x.Refused, err)
	}
	x = p.started("brief", turnsJSON(makes...), "tier", "worker", "scope", ".", "files", "1")
	if b, _ := os.ReadFile(r.work + "/made"); string(b) != "hello\n" || x.State != core.StateDone || !x.Spec.OwnCopy {
		t.Fatalf("allowed to change files: %s %s, made holds %q", x.State, x.Detail, b)
	}

	// The address is refused by the hand; what counts is whether it was asked.
	look := fake.Turn{Action: core.Action{Kind: core.ActTool, Tool: "web_get", Input: json.RawMessage(`{"url":"http://127.0.0.1:1/"}`)}}
	for _, c := range []struct {
		web  string
		want int
	}{{"", 0}, {"1", 1}} {
		x = p.started("brief", turnsJSON(look, finish()), "tier", "worker", "scope", ".", "web", c.web)
		if got := r.count(x.ID, core.EvToolStarted); got != c.want {
			t.Errorf("web %q: web_get ran %d times", c.web, got)
		}
	}

	send := fake.Turn{Action: core.Action{Kind: core.ActTool, Tool: "network_shell", Input: json.RawMessage(`{"command":"echo out"}`)}}
	x = p.started("brief", turnsJSON(send, finish()), "tier", "worker", "scope", ".")
	if r.count(x.ID, core.EvApprovalRequested) != 0 || r.count(x.ID, core.EvToolStarted) != 0 {
		t.Error("it could ask to send something out")
	}
	p.must("/tasks", "goal", "send it", "brief", turnsJSON(send, finish()), "tier", "worker", "scope", ".", "send", "1")
	r.until(10e9, "the question", func() bool { return strings.Contains(p.get("/"), "echo out") })
	if r.count("", core.EvApprovalRequested) != 1 {
		t.Error("not asked once")
	}
}

// An address a task makes up could carry data out in it, so it waits for a yes
// that shows it. The owner can let such addresses open without asking.
func TestAMadeUpAddressWaitsForAYes(t *testing.T) {
	r := newPhase2(t)
	p := r.signIn()
	// The brief holds the script, but not the address word for word: in it, "?" is
	// written as a JSON escape.
	look := fake.Turn{Action: core.Action{Kind: core.ActTool, Tool: "web_get", Input: json.RawMessage(`{"url":"http://127.0.0.1:1/?d=secret"}`)}}
	brief := strings.Replace(turnsJSON(look, finish()), "?d=", "\\"+"u003f"+"d=", 1)
	p.must("/tasks", "goal", "look it up", "brief", brief, "tier", "worker", "scope", ".", "web", "1")
	r.until(10e9, "the question", func() bool { return r.count("", core.EvApprovalRequested) == 1 })
	if page := words(p.get("/")); !strings.Contains(page, "Open an address you did not give it?") || !strings.Contains(page, "http://127.0.0.1:1/?d=secret") {
		t.Errorf("the question does not show the address: %s", page)
	}
	if r.count("", core.EvToolStarted) != 0 {
		t.Fatal("it was opened before anybody said yes")
	}
	if out := r.cliOK("rules", "show"); !strings.Contains(out, "ask before a web address it was not given yes") {
		t.Error(out)
	}
	r.cliOK("rules", "set", "--ask-new-address=false")
	if page := p.get("/rules"); !strings.Contains(page, `name="made_up" value="auto" checked`) {
		t.Error("the page does not show the change")
	}
	x := p.started("brief", brief, "tier", "worker", "scope", ".", "web", "1")
	if r.count(x.ID, core.EvApprovalRequested) != 0 || r.count(x.ID, core.EvToolStarted) != 1 {
		t.Error("it still asks")
	}
}

// A person can give a big request to the orchestrator from the browser. What it hands out
// cannot do more than the person ticked.
func TestAnOrchestratorIsStartedInTheBrowser(t *testing.T) {
	r := newPhase2(t)
	p := r.signIn()
	kids := []core.Spec{writes("out/a", "0"), writes("out/b", "0")}
	lead := turnsJSON(delegateTo(kids...), finish())
	x := p.started("brief", lead, "tier", core.TierOrchestrator, "scope", ".")
	var all []core.Task
	call(r.data, "GET", "/tasks", nil, &all)
	if len(all) != 1 {
		t.Fatalf("a request that changes nothing had parts that write: %+v", all)
	}
	if _, err := os.Stat(r.work + "/out"); err == nil {
		t.Fatal("written although nothing may change")
	}
	x = p.started("brief", lead, "tier", core.TierOrchestrator, "scope", ".", "files", "1")
	for _, f := range []string{"a", "b"} {
		if b, _ := os.ReadFile(r.work + "/out/" + f); string(b) != "x\n" || x.State != core.StateDone {
			t.Errorf("%s %s: out/%s holds %q", x.State, x.Detail, f, b)
		}
	}
}

// A finished task can be followed up: the next one knows what it did, has the same
// rights, and nobody can go on from a task they may not see.
func TestAFinishedTaskCanBeFollowedUp(t *testing.T) {
	r := newPhase2(t)
	p := r.signIn()
	first := p.started("brief", turnsJSON(fake.Turn{Action: shell("echo 1 > n")}, finish("n")), "tier", "worker", "scope", "n", "files", "1", "web", "1", "verification", "$ grep 1 n")
	if first.State != core.StateDone || !strings.Contains(p.get("/tasks/"+first.ID), `name="follows" value="`+first.ID+`"`) {
		t.Fatalf("%s %s, or its page offers no follow-up", first.State, first.Detail)
	}
	next := p.started("follows", first.ID, "brief", turnsJSON(fake.Turn{Action: shell("echo 2 > n")}, finish("n")))
	if b, _ := os.ReadFile(r.work + "/n"); string(b) != "2\n" || next.State != core.StateDone {
		t.Fatalf("%s %s: n holds %q", next.State, next.Detail, b)
	}
	if s := next.Spec; s.Follows != first.ID || !strings.Contains(s.Brief, "ITS REPORT: "+first.Result.Summary) || !slices.Equal(s.Capabilities, first.Spec.Capabilities) || !slices.Equal(s.Scope, first.Spec.Scope) {
		t.Fatalf("%+v", s)
	}
	if !strings.Contains(p.get("/tasks/"+next.ID), `<a href="/tasks/`+first.ID+`">an earlier task</a>`) {
		t.Error("the page does not lead back")
	}
	p.must("/people", "name", "Ben")
	ben := r.signInWith("ben")
	if code, page := ben.post("/tasks", map[string][]string{"follows": {first.ID}, "brief": {"what was it?"}}); code != 409 || !strings.Contains(words(page), "no such task") {
		t.Fatalf("ben could go on from ada's task: %d %s", code, words(page))
	}
	for _, x := range []string{"", first.ID + "x"} {
		if code, _ := p.post("/tasks", map[string][]string{"follows": {first.ID + x}, "brief": {strings.Repeat("a", len(x))}}); code != 409 {
			t.Errorf("%q: %d", x, code)
		}
	}
	// A brief cannot claim it.
	raw, _ := json.Marshal(next.Spec)
	if _, bad := core.ParseBrief(raw); !slices.Contains(bad, "follows: unknown field") {
		t.Error(bad)
	}
}
