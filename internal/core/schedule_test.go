package core

import "testing"

// Fix 11, measured Dec 29: the nightly memory schedule created 9 tasks, 8
// identically titled, with nothing tying them to the one window. Runs and
// their fan-out are keyed by schedule+window, so a repeat of the window
// dedupes instead of creating them again, and titles distinguish siblings.
func TestScheduleRunIdempotency(t *testing.T) {
	due := "2026-12-29T03:30:00Z"
	if RunKey("s_memory", due) != RunKey("s_memory", due) {
		t.Fatal("same schedule and window, different keys")
	}
	if RunKey("s_memory", due) == RunKey("s_memory", "2026-12-30T03:30:00Z") {
		t.Fatal("different windows share a key")
	}
	if RunKey("s_memory", due) == RunKey("s_other", due) {
		t.Fatal("different schedules share a key")
	}
	// Fan-out ids are deterministic per window and distinct per slot.
	seen := map[string]bool{}
	for i := range 9 {
		id := ScheduleTaskID("s_memory", due, i)
		if id != ScheduleTaskID("s_memory", due, i) || seen[id] {
			t.Fatalf("fan-out id %d not deterministic/distinct: %s", i, id)
		}
		seen[id] = true
	}
	if ScheduleTaskID("s_memory", due, 0) == ScheduleTaskID("s_memory", "2026-12-30T03:30:00Z", 0) {
		t.Fatal("next window reuses a task id")
	}
	// Titles distinguish the 8 identical siblings; a single task is plain.
	if got := FanOutGoal("Note what 8 finished tasks taught", 2, 8); got != "Note what 8 finished tasks taught (3 of 8)" {
		t.Fatalf("fan-out title %q", got)
	}
	if got := FanOutGoal("Note what 8 finished tasks taught", 0, 1); got != "Note what 8 finished tasks taught" {
		t.Fatalf("single title %q", got)
	}
}

// A repeated window creates nothing new: every key it wants is already seen.
func TestScheduleFanOutDedupes(t *testing.T) {
	due := "2026-12-29T03:30:00Z"
	keys := make([]string, 9)
	for i := range keys {
		keys[i] = ScheduleTaskID("s_memory", due, i)
	}
	seen := map[string]bool{}
	if got := DedupeKeys(keys, seen); len(got) != 9 {
		t.Fatalf("first run created %d of 9", len(got))
	}
	if got := DedupeKeys(keys, seen); len(got) != 0 {
		t.Fatalf("repeated window created %d duplicates", len(got))
	}
	// Duplicates inside one fan-out collapse to the first.
	if got := DedupeKeys([]string{"a", "b", "a", "", "b", "c"}, map[string]bool{}); len(got) != 3 || got[2] != 5 {
		t.Fatalf("in-batch dedupe: %v", got)
	}
}
