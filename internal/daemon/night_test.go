package daemon

import (
	"strings"
	"testing"
	"time"

	"zmora/internal/core"
)

func TestNightShowsWhenThingsRan(t *testing.T) {
	now := time.Date(2026, 1, 2, 9, 0, 0, 0, time.UTC)
	when := func(d time.Duration) string { return now.Add(-d).Format(time.RFC3339) }
	mk := func(id, state string, start, end time.Duration) core.Task {
		return core.Task{ID: id, Tier: core.TierHelpers, State: state, StartedAt: when(start), UpdatedAt: when(end), Spec: core.Spec{Goal: id}}
	}
	h := time.Hour
	waits := mk("waits", core.StateWaiting, 4*h, 3*h)
	p := BoardPage{
		Running: []Row{{T: mk("running", core.StateRunning, 6*h, 5*h)}, {T: waits}},
		Pending: []core.Task{waits}, // also under Running: drawn once
		Ended: []Row{{T: mk("old", core.StateDone, 20*h, 15*h)}, {T: mk("half", core.StateDone, 18*h, 9*h)},
			{T: mk("never started", core.StateKilled, 0, 0)}},
	}
	p.Ended[2].T.StartedAt = ""
	n := nightAt(p, now)
	if len(n.Lanes) != 1 || len(n.Lanes[0].Rows) != 2 {
		t.Fatalf("lanes: %+v", n.Lanes)
	}
	got := map[string]string{}
	for _, r := range n.Lanes[0].Rows {
		for _, b := range r {
			if got[b.ID+" "+b.Key] != "" {
				t.Errorf("%s drawn twice", b.ID)
			}
			got[b.ID+" "+b.Key] = string(b.Style)
		}
	}
	want := map[string]string{
		"half done":       "left:0.00%;width:25.00%",
		"running running": "right:0.00%;width:50.00%",
		"waits ran":       "right:25.00%;width:8.33%",
		"waits needs":     "right:0.00%;width:25.00%",
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: %q, want %q", k, got[k], v)
		}
	}
	if len(got) != len(want) {
		t.Errorf("drawn: %v", got)
	}
	if !strings.Contains(n.Said, "1 task finished, 0 failed, 2 still open") {
		t.Error(n.Said)
	}
}

func TestNightFitsWhatThereIs(t *testing.T) {
	now := time.Date(2026, 1, 2, 9, 5, 0, 0, time.UTC)
	for age, want := range map[time.Duration]string{30 * time.Second: "Last hour", 2 * time.Hour: "Last 3 hours", 5 * time.Hour: "Last 12 hours", 90 * time.Hour: "Last 12 hours"} {
		s := now.Add(-age).Format(time.RFC3339)
		n := nightAt(BoardPage{Running: []Row{{T: core.Task{ID: "t", Tier: core.TierHelpers, State: core.StateRunning, StartedAt: s}}}}, now)
		if n.Title != want || len(n.Hours) < 2 || len(n.Hours) > 4 {
			t.Errorf("%s: %q with %d times", age, n.Title, len(n.Hours))
		}
	}
}

func TestNightStaysShortHoweverManyRan(t *testing.T) {
	now := time.Now()
	var p BoardPage
	for range 60 {
		p.Running = append(p.Running, Row{T: core.Task{ID: newID("t"), Tier: core.TierOrchestrator, State: core.StateRunning, StartedAt: now.Add(-time.Hour).Format(time.RFC3339)}})
	}
	if n := nightAt(p, now); len(n.Lanes[0].Rows) != nightRows {
		t.Errorf("%d rows", len(n.Lanes[0].Rows))
	}
}

func TestNightShowsTheHarnesssOwnWork(t *testing.T) {
	now := time.Date(2026, 1, 2, 9, 0, 0, 0, time.UTC)
	p := BoardPage{}
	for _, role := range []string{core.RoleMemory, core.RoleMerge, core.RoleTrouble} {
		p.Ended = append(p.Ended, Row{T: core.Task{ID: role, Tier: role, State: core.StateDone, StartedAt: now.Add(-20 * time.Minute).Format(time.RFC3339), UpdatedAt: now.Add(-10 * time.Minute).Format(time.RFC3339), Spec: core.Spec{Goal: role}}})
	}
	if n := nightAt(p, now); len(n.Lanes) != 1 || n.Lanes[0].Tier != nightUpkeep || len(n.Lanes[0].Rows) != 3 {
		t.Errorf("%+v", n.Lanes)
	}
}
