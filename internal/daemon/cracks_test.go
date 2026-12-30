package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"zmora/internal/store"

	"zmora/internal/core"
)

// A negative max_usd must be refused on the Ask/MCP path too, not read
// downstream as no cap at all.
func TestNegativeMaxUSDRefused(t *testing.T) {
	e, _ := fullEngine(t)
	full := seatKey("f10001", "ada", "muse", Rights{Full: true, TaskUSD: 1, DayUSD: 5})
	if _, err := e.AskByKey(full, Ask{Request: "do a thing", MaxUSD: -1}); err == nil ||
		!strings.Contains(err.Error(), "negative") {
		t.Fatalf("AskByKey negative max_usd: %v", err)
	}
	plain := APIKey{ID: "k1", Person: "ada", Name: "plain"}
	sp := core.Spec{Goal: "g", Brief: "b", Budget: core.Budget{MaxCostUSD: -5}}
	if _, err := e.startByKey(plain, sp, nil); err == nil ||
		!strings.Contains(err.Error(), "negative") {
		t.Fatalf("startByKey negative budget: %v", err)
	}
}

// Host actions (update, restart, rollback) need an owner's full seat,
// like every sibling admin route — a non-owner's Full seat is not enough.
func TestHostActionNeedsOwnerFullSeat(t *testing.T) {
	e, _ := fullEngine(t)
	s := &web{e: e}
	mux := http.NewServeMux()
	s.observeRoutes(mux)
	post := func(k APIKey) int {
		// A bogus action: 400 means it passed the seat check and failed
		// validation; 403 means the seat was refused. Nothing starts.
		r := httptest.NewRequest("POST", "/api/v1/admin/host/bogus", nil)
		r = r.WithContext(context.WithValue(r.Context(), keyKey{}, k))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w.Code
	}
	for _, c := range []struct {
		name string
		k    APIKey
		want int
	}{
		{"owner full", seatKey("f1", "ada", "muse", Rights{Full: true}), 400},
		{"non-owner full", seatKey("f2", "ben", "bens", Rights{Full: true}), 403},
		{"owner plain", seatKey("p1", "ada", "other", Rights{Files: true}), 403},
		{"no agent", APIKey{ID: "k1", Person: "ada", Name: "plain"}, 403},
	} {
		if code := post(c.k); code != c.want {
			t.Errorf("%s: %d, want %d", c.name, code, c.want)
		}
	}
}

// A blocked helper whose parent has ended is stopped with a reason, not
// left in needs_answer; a helper whose parent is merely blocked itself,
// and a board helper, are left alone.
func TestOrphanedBlockedHelperEnds(t *testing.T) {
	e, _ := fullEngine(t)
	mk := func(id string, sp core.Spec) {
		t.Helper()
		if err := e.commit(core.EvTaskCreated, "ada", id, sp); err != nil {
			t.Fatal(err)
		}
	}
	block := func(id string) {
		t.Helper()
		if err := e.commit(core.EvTaskDispatched, "ada", id, core.Dispatched{Tier: core.TierHelpers}); err != nil {
			t.Fatal(err)
		}
		if err := e.commit(core.EvTaskBlocked, "ada", id,
			core.Blocked{Reason: core.ReasonWorker, Detail: "which one?"}); err != nil {
			t.Fatal(err)
		}
	}
	mk("parent", core.Spec{Goal: "g", Brief: "b"})
	mk("child", core.Spec{Goal: "g", Brief: "b", ParentID: "parent", Tier: core.TierHelpers})
	mk("board", core.Spec{Goal: "g", Brief: "b", ParentID: "parent", Lifetime: core.Board})
	mk("waiting-parent", core.Spec{Goal: "g", Brief: "b"})
	mk("kept", core.Spec{Goal: "g", Brief: "b", ParentID: "waiting-parent"})
	block("child")
	block("board")
	block("waiting-parent")
	block("kept")
	if err := e.commit(core.EvTaskKilled, "ada", "parent",
		core.Killed{By: "ada", Reason: "done with it"}); err != nil {
		t.Fatal(err)
	}
	if err := e.endOrphans(); err != nil {
		t.Fatal(err)
	}
	child, _ := e.Task("child")
	if child.State != core.StateKilled || !strings.Contains(child.Detail, "nobody is waiting") {
		t.Fatalf("orphaned child: %s %q", child.State, child.Detail)
	}
	for _, id := range []string{"board", "kept"} {
		if got, _ := e.Task(id); got.State != core.StateBlocked {
			t.Fatalf("%s: %s, want still blocked", id, got.State)
		}
	}
}

// Queue waits are visible: the timeline carries held/unheld with the
// wait, and platform counts who is waiting for a slot.
func TestQueueWaitIsVisible(t *testing.T) {
	evs := logOf(
		core.EvTaskHeld, core.Held{Why: "waiting for a free model slot: 4 of 4 in use"},
		core.EvTaskUnheld, core.Unheld{WaitedMS: 2500},
	)
	steps := routeOf(evs)
	if len(steps) != 2 || steps[0].Kind != "waiting" ||
		!strings.Contains(steps[0].Detail, "waiting for a free model slot") ||
		!strings.Contains(steps[1].Detail, "2.5s") {
		t.Fatalf("timeline waiting steps: %+v", steps)
	}
	e, _ := fullEngine(t)
	if err := e.commit(core.EvTaskCreated, "ada", "queued1", core.Spec{Goal: "g", Brief: "b"}); err != nil {
		t.Fatal(err)
	}
	if err := e.commit(core.EvTaskHeld, "ada", "queued1",
		core.Held{Why: "waiting for a free model slot: 4 of 4 in use"}); err != nil {
		t.Fatal(err)
	}
	out := e.platformState(context.Background(), "ada", nil)
	if out["waiting_for_slot"] != 1 {
		t.Fatalf("platform waiting_for_slot: %v", out["waiting_for_slot"])
	}
	if state, note := outside(mustTask(t, e, "queued1")); state != "queued" ||
		!strings.Contains(note, "waiting for a free model slot") {
		t.Fatalf("outside queued: %s %q", state, note)
	}
}

func mustTask(t *testing.T, e *Engine, id string) core.Task {
	t.Helper()
	got, ok := e.Task(id)
	if !ok {
		t.Fatalf("no task %s", id)
	}
	return got
}

// Estimated usage is labelled in the aggregates, not only per step: the
// cost rows behind the Costs page and the task record both carry it.
func TestEstimatedUsageInAggregates(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "zmora.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	payload, _ := json.Marshal(core.ModelUsed{Tier: core.TierOrchestrator, Model: "sonnet",
		Plan:  core.Plan{Provider: "claude", Billing: "metered"},
		Usage: core.Usage{TokensIn: 4200, CostUSD: 0.01, Estimated: true}, Error: "died"})
	ev := core.Event{TS: "2030-03-04T09:00:00Z", Profile: "ada", Type: core.EvModelUsed, Payload: payload}
	if _, err := st.Append(ev, nil); err != nil {
		t.Fatal(err)
	}
	rows, err := st.Costs()
	if err != nil || len(rows) != 1 || rows[0].EstimatedCalls != 1 {
		t.Fatalf("cost rows %+v err %v", rows, err)
	}
	// And a rebuild (every start) keeps it: the views are refolded.
	if _, err := st.Rebuild(nil); err != nil {
		t.Fatal(err)
	}
	if rows, err = st.Costs(); err != nil || len(rows) != 1 || rows[0].EstimatedCalls != 1 {
		t.Fatalf("after rebuild %+v err %v", rows, err)
	}
	task := core.Task{ID: "t1", Usage: core.Usage{Estimated: true}}
	if got := apiTask(task); !got.UsageEstimated {
		t.Fatalf("api task hides estimated usage: %+v", got)
	}
}

// A knowledge base folder that exists but is empty is its own state,
// never "ok": that is what an unmounted share leaves behind, and
// writes landing there split from the real notes.
func TestKnowledgeBaseEmptyIsNotOK(t *testing.T) {
	e := &Engine{}
	dir := t.TempDir()
	kb := e.knowledgeBase("ada", dir, "log.md", 0)
	if kb.State != "empty" || !kb.Exists || !kb.Readable || kb.Entries != 0 || kb.Detail == "" {
		t.Fatalf("empty kb %+v", kb)
	}
	if err := os.WriteFile(filepath.Join(dir, "note.md"), []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	if kb := e.knowledgeBase("ada", dir, "log.md", 0); kb.State != "ok" || kb.Entries != 1 {
		t.Fatalf("kb with a note %+v", kb)
	}
	if kb := e.knowledgeBase("ada", filepath.Join(dir, "gone"), "log.md", 0); kb.State != "missing" {
		t.Fatalf("missing kb %+v", kb)
	}
	if kb := e.knowledgeBase("ada", filepath.Join(dir, "note.md"), "log.md", 0); kb.State != "not_a_folder" {
		t.Fatalf("file kb %+v", kb)
	}
}

// Parallel calls needing cards: one card per task at a time, the next
// after the answer, and the card says where it sits in the batch so a
// second card does not look like the first one returning. Cards from
// different tasks all list, soonest to close first.
func TestParallelApprovalCardsAreSerialAndLabelled(t *testing.T) {
	mk := func(id, callID string, expires string) core.Task {
		appr := &core.Approval{CallID: callID, Tool: "web_get", Class: core.ClassExternalRead,
			Input: json.RawMessage(`{"url":"https://example.com/a"}`), ExpiresAt: expires}
		c1 := &core.Call{ToolRequested: core.ToolRequested{CallID: callID, Tool: "web_get",
			Class: core.ClassExternalRead, Input: appr.Input}, State: core.CallRequested, Approval: appr}
		c2 := &core.Call{ToolRequested: core.ToolRequested{CallID: callID + "b", Tool: "web_get",
			Class: core.ClassExternalRead, Input: json.RawMessage(`{"url":"https://example.com/b"}`)},
			State: core.CallRequested}
		return core.Task{ID: id, Profile: "ada", State: core.StateWaiting,
			Spec:  core.Spec{Goal: "g"},
			Steps: []core.Step{{N: 1, Call: c1, Also: []*core.Call{c2}}}}
	}
	a := uiAskOf(mk("t1", "c1", "2030-03-04T10:00:00Z"), false, false)
	if a == nil || !strings.Contains(a.Batch, "Call 1 of 2") || !strings.Contains(a.Batch, "one at a time") {
		t.Fatalf("batch card %+v", a)
	}
	asks := uiAsks([]core.Task{mk("t1", "c1", "2030-03-04T10:00:00Z"),
		mk("t2", "c2", "2030-03-04T09:00:00Z")}, false)
	if len(asks) != 2 || asks[0].T.ID != "t2" || asks[1].T.ID != "t1" {
		t.Fatalf("cards across tasks lost or misordered: %d", len(asks))
	}
}

// Revoking full access mid-task takes effect on the next call: a
// network_shell that needed no card only because the task was trusted
// must not run card-free in the jail (where it would get the network
// and the credential paths). Ordinary jail shell still runs; a call a
// person already approved still runs.
func TestRevokeMidTaskStopsCardFreeNetworkShell(t *testing.T) {
	r, _ := settings(t)
	e := &Engine{cfg: Config{Settings: r}}
	seat := APIKey{ID: "a", Person: "ada", Agent: &Rights{Files: true}} // Full taken away
	e.agentsAll = func() []APIKey { return []APIKey{seat} }
	task := core.Task{Profile: "ada", Spec: core.Spec{Trusted: true,
		Agent: &core.ByAgent{ID: "a", Full: true}}}
	call := func(tool, class string) core.Call {
		return core.Call{ToolRequested: core.ToolRequested{CallID: "c", Tool: tool, Class: class,
			Input: json.RawMessage(`{"command":"curl https://example.com"}`)}}
	}
	for _, tc := range []struct {
		tool, class string
		refused     bool
	}{
		{"network_shell", core.ClassExternalWrite, true},
		{core.HostUpkeep, core.ClassHost, true},
		{"shell", core.ClassWork, false}, // jail shell needs no card either way
		{"platform", core.ClassRead, false},
	} {
		why := e.revokedRefusal(task, call(tc.tool, tc.class))
		if (why != "") != tc.refused {
			t.Errorf("%s: refusal %q, want refused=%v", tc.tool, why, tc.refused)
		}
	}
	approved := call("network_shell", core.ClassExternalWrite)
	approved.Approval = &core.Approval{Decision: core.Approve}
	if why := e.revokedRefusal(task, approved); why != "" {
		t.Errorf("approved call refused: %q", why)
	}
	// With Full still in place nothing is refused.
	seat.Agent = &Rights{Full: true}
	if why := e.revokedRefusal(task, call("network_shell", core.ClassExternalWrite)); why != "" {
		t.Errorf("trusted call refused: %q", why)
	}
	// The owner's own task after losing ownership is refused the same way.
	owner := core.Task{Profile: "ben", Spec: core.Spec{Trusted: true}}
	if why := e.revokedRefusal(owner, call("network_shell", core.ClassExternalWrite)); why == "" {
		t.Error("non-owner kept card-free network_shell")
	}
}
