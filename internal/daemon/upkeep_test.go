package daemon

import (
	"testing"

	"zmora/internal/core"
	"zmora/internal/model"
)

// The merge task's id follows the schedule window, not the fact set: the
// same window dedupes, a failed set is retried by the next window, and a
// set a finished merge read is not read again.
func TestMergeTaskIsWindowKeyed(t *testing.T) {
	e, _ := fullEngine(t)
	if err := e.cfg.Settings.Update(func(c *model.Config) error {
		c.Chains["ada"][core.RoleMerge] = model.Chain{OnFallback: model.Tell, Steps: []model.Step{{Provider: "any-other-api", Model: "side"}}}
		return nil
	}, nil); err != nil {
		t.Fatal(err)
	}
	seedFact(t, e, "ada", "t_seed", "The harbour light is amber.", "harbour light", "amber")
	seedFact(t, e, "ada", "t_seed", "The beacon is amber.", "beacon", "amber")

	due1, due2 := "2026-12-29T03:00:00Z", "2026-12-30T03:00:00Z"
	id1, err := e.startMerge("ada", "s_nightly", due1)
	if err != nil || id1 == "" {
		t.Fatalf("first window: %q %v", id1, err)
	}
	if want := core.ScheduleTaskID("s_nightly/"+core.JobMerge, due1, 0); id1 != want {
		t.Fatalf("id %q, want window-keyed %q", id1, want)
	}
	// Same window again: the task already there, no second one.
	if again, err := e.startMerge("ada", "s_nightly", due1); err != nil || again != id1 {
		t.Fatalf("same window: %q %v", again, err)
	}
	// Still running in the next window: not read twice at once.
	if next, err := e.startMerge("ada", "s_nightly", due2); err != nil || next != "" {
		t.Fatalf("while running: %q %v", next, err)
	}
	// It failed: the next window retries the same set under its own id.
	e.mu.Lock()
	failed := e.tasks[id1]
	failed.State = core.StateFailed
	e.tasks[id1] = failed
	e.mu.Unlock()
	id2, err := e.startMerge("ada", "s_nightly", due2)
	if err != nil || id2 == "" || id2 == id1 {
		t.Fatalf("retry window: %q %v", id2, err)
	}
	// It finished: the set is not read again in a later window.
	e.mu.Lock()
	done := e.tasks[id2]
	done.State = core.StateDone
	e.tasks[id2] = done
	e.mu.Unlock()
	if next, err := e.startMerge("ada", "s_nightly", "2026-12-31T03:00:00Z"); err != nil || next != "" {
		t.Fatalf("after done: %q %v", next, err)
	}
}
