package daemon

import (
	"testing"
	"time"

	"zmora/internal/core"
)

func TestSharedWork(t *testing.T) {
	t0 := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	task := func(id, parent, life string, start, end int) core.Task {
		when := func(s int) string { return t0.Add(time.Duration(s) * time.Second).Format(time.RFC3339Nano) }
		return core.Task{ID: id, Spec: core.Spec{ParentID: parent, Lifetime: life, Goal: id}, State: core.StateDone, CreatedAt: when(start), StartedAt: when(start), UpdatedAt: when(end), PastSteps: 3}
	}
	open := task("open", "", core.Board, 0, 0)
	open.State = core.StateRunning
	never := task("never", "one", core.Ephemeral, 0, 50)
	never.StartedAt = ""
	got := shared([]core.Task{
		task("wide", "", core.Board, 0, 60),
		task("a", "wide", core.Ephemeral, 5, 20), task("b", "wide", core.Ephemeral, 6, 20), task("c", "wide", core.Ephemeral, 7, 20),
		task("d", "wide", core.Ephemeral, 20, 30),     // takes the place of one that ended
		task("under", "d", core.Ephemeral, 21, 22),    // a helper of a helper
		task("apart", "wide", core.Board, 5, 20),      // nobody waited for it
		task("one", "", core.Board, 0, 100),           //
		task("e", "one", core.Ephemeral, 1, 1),        // over within the clock's step
		never,                                         //
		task("alone", "", core.Board, 0, 5),           // no help
		open, task("f", "open", core.Ephemeral, 1, 2), // not over
	}, map[string][2]int{"wide": {0, 100}, "a": {200, 0}, "under": {100, 0}, "apart": {0, 9999}})
	if len(got.Tasks) != 2 {
		t.Fatalf("%+v", got.Tasks)
	}
	one, wide := got.Tasks[0], got.Tasks[1]
	if wide.ID != "wide" || wide.Helpers != 5 || wide.Width != 3 || wide.Rounds != 3 || wide.WallS != 60 || wide.LocalTokens != 300 || wide.CloudTokens != 100 || wide.LocalPct() != 75 {
		t.Errorf("%+v", wide)
	}
	if one.Helpers != 2 || one.Width != 1 {
		t.Errorf("%+v", one)
	}
	if len(got.Widths) != 2 || got.Widths[0].Tasks != 1 || got.Widths[1].From != 2 || got.Widths[1].PerHelp != 0.6 || got.Widths[1].LocalPct != 75 {
		t.Errorf("%+v", got.Widths)
	}
}
