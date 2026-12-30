package daemon

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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
		if err := e.commit(core.EvTaskDispatched, "ada", id, core.Dispatched{Tier: core.TierLocal}); err != nil {
			t.Fatal(err)
		}
		if err := e.commit(core.EvTaskBlocked, "ada", id,
			core.Blocked{Reason: core.ReasonWorker, Detail: "which one?"}); err != nil {
			t.Fatal(err)
		}
	}
	mk("parent", core.Spec{Goal: "g", Brief: "b"})
	mk("child", core.Spec{Goal: "g", Brief: "b", ParentID: "parent", Tier: core.TierLocal})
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
