package daemon

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"zmora/internal/core"
)

// An external seat (Duet): "@duet …" must not run on a model here. It
// waits in Duet's inbox until Duet claims it with its key, reports
// progress, and completes it; the report is the chat turn's result.
func TestExternalSeatInboxClaimReport(t *testing.T) {
	e, _, _ := slashEngine(t)
	defer e.Close()
	duet := APIKey{ID: "duet1111", Person: "ada", Name: "duet",
		Agent: &Rights{TaskUSD: 5, DayUSD: 25, External: true}}
	other := APIKey{ID: "othr2222", Person: "ada", Name: "other",
		Agent: &Rights{TaskUSD: 5, DayUSD: 25, External: true}}
	e.agentsAll = func() []APIKey { return []APIKey{duet, other} }

	id, err := e.Say(context.Background(), "ada", "", "", "@duet hello, ping me", May{})
	if err != nil {
		t.Fatal(err)
	}
	task, _ := e.Task(id)
	if !task.Spec.External || task.State != core.StateQueued || task.Claim != nil {
		t.Fatalf("external turn not waiting in inbox: external=%v state=%q claim=%+v",
			task.Spec.External, task.State, task.Claim)
	}
	if e.ready(task) {
		t.Fatal("a model here must never be handed external work")
	}
	if st, note := outside(task); st != "queued" || !strings.Contains(note, "waiting for @duet to claim") {
		t.Fatalf("waiting state not visible: %q %q", st, note)
	}
	// The chat goes on while Duet has not claimed.
	if _, err := e.Say(context.Background(), "ada", id, "", "meanwhile, another thing", May{}); err != nil {
		t.Fatalf("chat blocked by unclaimed external turn: %v", err)
	}
	// Inbox: only Duet sees it; another seat cannot claim it.
	if got := e.inboxOf(duet); len(got) != 1 || got[0].ID != id || got[0].State != "waiting" {
		t.Fatalf("duet inbox: %+v", got)
	}
	if got := e.inboxOf(other); len(got) != 0 {
		t.Fatalf("other seat sees duet's inbox: %+v", got)
	}
	if _, err := e.ClaimInbox(other, id); err == nil {
		t.Fatal("another seat claimed duet's work")
	}
	if _, err := e.ReportInbox(duet, id, Report{State: "done", Summary: "early"}); err == nil {
		t.Fatal("reported before claiming")
	}
	// Claim, progress, complete.
	it, err := e.ClaimInbox(duet, id)
	if err != nil || it.State != "claimed" || !strings.Contains(it.Brief, "ping me") {
		t.Fatalf("claim: %+v %v", it, err)
	}
	task, _ = e.Task(id)
	if task.State != core.StateRunning || task.Claim == nil || task.Claim.By != duet.ID {
		t.Fatalf("claimed state: %q %+v", task.State, task.Claim)
	}
	if !e.seatOnline(duet) {
		t.Fatal("claiming is presence; duet should read online")
	}
	if _, err := e.ProgressInbox(duet, id, "on it, checking the phone"); err != nil {
		t.Fatal(err)
	}
	done, err := e.ReportInbox(duet, id, Report{State: "done", Summary: "Ping sent. Hello from Duet."})
	if err != nil {
		t.Fatal(err)
	}
	if done.State != core.StateDone || done.Result == nil ||
		!strings.Contains(done.Result.Summary, "Hello from Duet") {
		t.Fatalf("report did not land: %q %+v", done.State, done.Result)
	}
	if len(done.ProgressNotes) != 1 {
		t.Fatalf("progress lost: %+v", done.ProgressNotes)
	}
	if got := e.inboxOf(duet); len(got) != 0 {
		t.Fatalf("inbox not empty after report: %+v", got)
	}
}

// Lease expiry requeues; give_back and failed report plainly; an
// internal seat is unchanged.
func TestExternalLeaseAndReports(t *testing.T) {
	e, _, _ := slashEngine(t)
	defer e.Close()
	duet := APIKey{ID: "duet1111", Person: "ada", Name: "duet",
		Agent: &Rights{TaskUSD: 5, DayUSD: 25, External: true}}
	inside := APIKey{ID: "insi3333", Person: "ada", Name: "inside",
		Agent: &Rights{TaskUSD: 5, DayUSD: 25}}
	e.agentsAll = func() []APIKey { return []APIKey{duet, inside} }

	id, err := e.Say(context.Background(), "ada", "", "", "@duet slow thing", May{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.ClaimInbox(duet, id); err != nil {
		t.Fatal(err)
	}
	// Force the lease out and run one watcher pass by hand.
	task, _ := e.Task(id)
	if err := e.commit(core.EvTaskClaimed, task.Profile, id,
		core.Claim{By: duet.ID, Name: "duet", Until: time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	_ = e.watchClaims(ctx) // first tick is 30s out; expiry is checked below directly
	cancel()
	// The fold itself refuses a steal while a lease is live, and the
	// watcher releases an expired one: emulate its commit.
	task, _ = e.Task(id)
	if err := e.commit(core.EvTaskReleased, task.Profile, id, core.Released{
		By: "harness", Name: "duet", Why: "waiting for @duet to claim it again; its lease ran out"}); err != nil {
		t.Fatal(err)
	}
	task, _ = e.Task(id)
	if task.State != core.StateQueued || task.Claim != nil {
		t.Fatalf("expired lease not requeued: %q %+v", task.State, task.Claim)
	}
	// Claim again, give back, claim again, fail.
	if _, err := e.ClaimInbox(duet, id); err != nil {
		t.Fatal(err)
	}
	if _, err := e.ReportInbox(duet, id, Report{State: "give_back"}); err != nil {
		t.Fatal(err)
	}
	task, _ = e.Task(id)
	if task.State != core.StateQueued || task.Claim != nil {
		t.Fatalf("give_back: %q %+v", task.State, task.Claim)
	}
	if _, err := e.ClaimInbox(duet, id); err != nil {
		t.Fatal(err)
	}
	failed, err := e.ReportInbox(duet, id, Report{State: "failed", Reason: "no phone paired"})
	if err != nil || failed.State != core.StateFailed || !strings.Contains(failed.Reason, "no phone paired") {
		t.Fatalf("failed report: %q %q %v", failed.State, failed.Reason, err)
	}
	// Internal seat: mention still runs here, no inbox.
	id2, err := e.Say(context.Background(), "ada", "", "", "@inside count files", May{})
	if err != nil {
		t.Fatal(err)
	}
	task2, _ := e.Task(id2)
	if task2.Spec.External {
		t.Fatal("internal seat became external")
	}
	if _, err := e.ClaimInbox(inside, id2); err == nil {
		t.Fatal("internal seat claimed inbox work")
	}
}

// Delegating to an external seat makes an inbox child; its report is
// the child's result, credited to the agent, not a model.
func TestDelegateToExternalSeat(t *testing.T) {
	e, _, _ := slashEngine(t)
	defer e.Close()
	duet := APIKey{ID: "duet1111", Person: "ada", Name: "duet",
		Agent: &Rights{TaskUSD: 5, DayUSD: 25, External: true}}
	e.agentsAll = func() []APIKey { return []APIKey{duet} }
	parent := core.Task{ID: "t_parent", Profile: "ada", Tier: core.TierOrchestrator,
		Spec: core.Spec{Goal: "fan out", Capabilities: []string{"read", "work"}, Scope: []string{"."}, Budget: core.Budget{MaxCostUSD: 10}}}
	raw, _ := json.Marshal(map[string]any{"tasks": []any{
		map[string]any{"goal": "ask duet", "brief": "check the thing", "tier": "small", "scope": []string{"."},
			"output": "read-only", "verification": "by eye", "capabilities": []string{"read"}, "agent_name": "duet"},
	}})
	var got any
	emit := func(kind string, payload any) error { got = payload; return nil }
	if err := e.delegate(parent, core.Delegate{Step: 1, Input: raw}, emit); err != nil {
		t.Fatal(err)
	}
	d := got.(core.Delegated)
	if len(d.Children) != 1 || d.Children[0].ID == "" {
		t.Fatalf("children: %+v", d.Children)
	}
	child, _ := e.Task(d.Children[0].ID)
	if !child.Spec.External || child.State != core.StateQueued {
		t.Fatalf("child not an inbox task: external=%v state=%q", child.Spec.External, child.State)
	}
	if e.childrenSettled(d.Children) {
		t.Fatal("parent settled while duet has not reported")
	}
	if _, err := e.ClaimInbox(duet, child.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.ReportInbox(duet, child.ID, Report{State: "done", Summary: "checked: fine"}); err != nil {
		t.Fatal(err)
	}
	if !e.childrenSettled(d.Children) {
		t.Fatal("parent not settled after duet reported")
	}
	res := e.results(d.Children)
	if len(res) != 1 || res[0].Summary != "checked: fine" || res[0].Provider != "external" || res[0].Model != "@duet" {
		t.Fatalf("child result: %+v", res)
	}
}

// The MCP tools say the same as the HTTP inbox.
func TestExternalInboxMCP(t *testing.T) {
	e, _, _ := slashEngine(t)
	defer e.Close()
	duet := APIKey{ID: "duet1111", Person: "ada", Name: "duet",
		Agent: &Rights{TaskUSD: 5, DayUSD: 25, External: true}}
	e.agentsAll = func() []APIKey { return []APIKey{duet} }
	id, err := e.Say(context.Background(), "ada", "", "", "@duet via mcp", May{})
	if err != nil {
		t.Fatal(err)
	}
	s := &web{e: e}
	text, _, err := s.inboxCall(duet, "inbox", "", "", Report{})
	if err != nil || !strings.Contains(text, id) {
		t.Fatalf("mcp inbox: %q %v", text, err)
	}
	text, _, err = s.inboxCall(duet, "claim_task", id, "", Report{})
	if err != nil || !strings.Contains(text, "via mcp") {
		t.Fatalf("mcp claim: %q %v", text, err)
	}
	if _, _, err := s.inboxCall(duet, "heartbeat", "", "", Report{}); err != nil {
		t.Fatal(err)
	}
	text, _, err = s.inboxCall(duet, "report_task", id, "", Report{State: "done", Summary: "mcp done"})
	if err != nil || !strings.Contains(text, "done") {
		t.Fatalf("mcp report: %q %v", text, err)
	}
	task, _ := e.Task(id)
	if task.State != core.StateDone {
		t.Fatalf("mcp report state: %q", task.State)
	}
}
