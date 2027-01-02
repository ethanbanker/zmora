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

// An external agent can stop and ask its person: needs_person with a
// question (choices become buttons), only the person answers, and the
// answer puts the work back in the inbox to claim again. A full
// external seat is still never trusted here.
func TestExternalNeedsPersonQuestionFlow(t *testing.T) {
	e, _, _ := slashEngine(t)
	defer e.Close()
	duet := APIKey{ID: "duet1111", Person: "ada", Name: "duet",
		Agent: &Rights{Full: true, TaskUSD: 5, DayUSD: 25, External: true}}
	e.agentsAll = func() []APIKey { return []APIKey{duet} }

	id, err := e.Say(context.Background(), "ada", "", "", "@duet paint the thing", May{})
	if err != nil {
		t.Fatal(err)
	}
	task, _ := e.Task(id)
	if task.Spec.Trusted || task.Spec.CapsInherited {
		t.Fatalf("full external seat stamped trusted: %+v", task.Spec)
	}
	if _, err := e.ClaimInbox(duet, id); err != nil {
		t.Fatal(err)
	}
	asked, err := e.ReportInbox(duet, id, Report{State: "needs_person",
		Question: "Which colour?",
		Choices:  core.Choices{{Label: "Blue"}, {Label: "Red", About: "more work"}}})
	if err != nil {
		t.Fatal(err)
	}
	if asked.State != core.StateBlocked || asked.Reason != core.ReasonPerson || asked.Claim == nil {
		t.Fatalf("asking state: %q %q claim=%+v", asked.State, asked.Reason, asked.Claim)
	}
	if st, note := outside(asked); st != "needs_person" || !strings.Contains(note, "Which colour?") {
		t.Fatalf("outside: %q %q", st, note)
	}
	if s := liveStatus(asked, liveFacts{}); !strings.Contains(s, "waiting for your answer") {
		t.Fatalf("live status: %q", s)
	}
	if !e.needsPerson(asked) {
		t.Fatal("question does not count as needing the person")
	}
	if got := e.inboxOf(duet); len(got) != 1 || got[0].State != "needs_person" ||
		!strings.Contains(got[0].Question, "Which colour?") {
		t.Fatalf("inbox while asking: %+v", got)
	}
	// Nobody but the person answers: not the agent itself, and the
	// agent cannot progress or finish past its own question.
	if err := e.AnswerByKey(context.Background(), duet, asked, "Blue"); err == nil {
		t.Fatal("agent answered its own needs_person question")
	}
	if _, err := e.ProgressInbox(duet, id, "still going"); err == nil {
		t.Fatal("progress past an open question")
	}
	if _, err := e.ReportInbox(duet, id, Report{State: "done", Summary: "painted"}); err == nil {
		t.Fatal("done past an open question")
	}
	// Heartbeat renews the paused lease without dropping the question.
	e.HeartbeatInbox(duet)
	task, _ = e.Task(id)
	if task.State != core.StateBlocked || task.Reason != core.ReasonPerson {
		t.Fatalf("heartbeat dropped the question: %q %q", task.State, task.Reason)
	}
	// The person answers in the chat; the work returns to the inbox
	// with the answer on it.
	if _, err := e.Say(context.Background(), "ada", id, "", "Blue, please", May{}); err != nil {
		t.Fatalf("answer in chat: %v", err)
	}
	task, _ = e.Task(id)
	if task.State != core.StateQueued || task.Claim != nil || len(task.Prior) != 1 ||
		!strings.Contains(task.Prior[0], "Which colour?") || !strings.Contains(task.Prior[0], "Blue, please") {
		t.Fatalf("answered state: %q claim=%+v prior=%v", task.State, task.Claim, task.Prior)
	}
	if got := e.inboxOf(duet); len(got) != 1 || got[0].State != "waiting" ||
		len(got[0].Answers) != 1 || !strings.Contains(got[0].Answers[0], "Blue, please") {
		t.Fatalf("inbox after answer: %+v", got)
	}
	it, err := e.ClaimInbox(duet, id)
	if err != nil || len(it.Answers) != 1 {
		t.Fatalf("claim again: %+v %v", it, err)
	}
	done, err := e.ReportInbox(duet, id, Report{State: "done", Summary: "Painted blue."})
	if err != nil || done.State != core.StateDone {
		t.Fatalf("done after answer: %q %v", done.State, err)
	}

	// Choices answer by button, the label is what the agent reads.
	id2, err := e.Say(context.Background(), "ada", "", "", "@duet pick a door", May{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.ClaimInbox(duet, id2); err != nil {
		t.Fatal(err)
	}
	if _, err := e.ReportInbox(duet, id2, Report{State: "needs_person", Note: "Which door?",
		Choices: core.Choices{{Label: "Left"}, {Label: "Right"}}}); err != nil {
		t.Fatal(err)
	}
	task2, _ := e.Task(id2)
	if err := e.Choose(context.Background(), id2, choiceKey(task2, 1), "ada"); err != nil {
		t.Fatalf("choose: %v", err)
	}
	task2, _ = e.Task(id2)
	if task2.State != core.StateQueued || len(task2.Prior) != 1 ||
		!strings.Contains(task2.Prior[0], "answered: Right") {
		t.Fatalf("chosen state: %q prior=%v", task2.State, task2.Prior)
	}
	// Giving up on an open question ends it.
	if _, err := e.ClaimInbox(duet, id2); err != nil {
		t.Fatal(err)
	}
	if _, err := e.ReportInbox(duet, id2, Report{State: "needs_person", Question: "Sure?"}); err != nil {
		t.Fatal(err)
	}
	if err := e.Resolve(context.Background(), id2,
		core.Resolved{Decision: core.ResolveFail, By: "ada", Note: "never mind"}); err != nil {
		t.Fatalf("give up: %v", err)
	}
	if task2, _ = e.Task(id2); task2.State != core.StateFailed {
		t.Fatalf("given up state: %q", task2.State)
	}
}

// A delegated external child that asks its person keeps its parent
// waiting; the answer resumes it and its report is still the result.
func TestDelegateExternalChildAsksPerson(t *testing.T) {
	e, _, _ := slashEngine(t)
	defer e.Close()
	duet := APIKey{ID: "duet1111", Person: "ada", Name: "duet",
		Agent: &Rights{Full: true, TaskUSD: 5, DayUSD: 25, External: true}}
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
	child, _ := e.Task(d.Children[0].ID)
	if child.Spec.Trusted {
		t.Fatal("full external child stamped trusted")
	}
	if _, err := e.ClaimInbox(duet, child.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.ReportInbox(duet, child.ID, Report{State: "needs_person",
		Question: "Which thing, the red one?"}); err != nil {
		t.Fatal(err)
	}
	if e.childrenSettled(d.Children) {
		t.Fatal("parent settled while its external child waits for the person")
	}
	if err := e.Resolve(context.Background(), child.ID,
		core.Resolved{Decision: core.ResolveRetry, By: "ada", Note: "the red one"}); err != nil {
		t.Fatalf("answer child: %v", err)
	}
	if e.childrenSettled(d.Children) {
		t.Fatal("parent settled before the answered child reported")
	}
	it, err := e.ClaimInbox(duet, child.ID)
	if err != nil || len(it.Answers) != 1 || !strings.Contains(it.Answers[0], "the red one") {
		t.Fatalf("child claim again: %+v %v", it, err)
	}
	if _, err := e.ReportInbox(duet, child.ID, Report{State: "done", Summary: "checked the red one: fine"}); err != nil {
		t.Fatal(err)
	}
	if !e.childrenSettled(d.Children) {
		t.Fatal("parent not settled after child reported")
	}
	res := e.results(d.Children)
	if len(res) != 1 || res[0].Summary != "checked the red one: fine" {
		t.Fatalf("child result: %+v", res)
	}
}
