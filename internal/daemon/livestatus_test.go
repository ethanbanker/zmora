package daemon

import (
	"strings"
	"testing"
	"time"

	"zmora/internal/core"
)

// The status line must say what a task is actually doing. Ethan's case:
// delegated to @Duet, waiting in its inbox, chat said "Starting".
func TestLiveStatusExternalWaiting(t *testing.T) {
	now := time.Date(2026, 12, 30, 22, 10, 0, 0, time.UTC)
	task := core.Task{ID: "t1", State: core.StateQueued,
		CreatedAt: "2026-12-30T22:03:00Z", UpdatedAt: "2026-12-30T22:03:00Z",
		Spec: core.Spec{External: true, Agent: &core.ByAgent{ID: "k1", Name: "Duet", External: true}}}

	got := liveStatus(task, liveFacts{Now: now, SeatKnown: true})
	for _, want := range []string{"Waiting for @Duet to claim it", "for 7m", "has not been seen yet"} {
		if !strings.Contains(got, want) {
			t.Errorf("external waiting: %q missing %q", got, want)
		}
	}
	if strings.Contains(got, "Starting") {
		t.Errorf("external waiting still generic: %q", got)
	}

	// Seen lately, and here now.
	got = liveStatus(task, liveFacts{Now: now, SeatKnown: true, SeatSeen: now.Add(-5 * time.Minute)})
	if !strings.Contains(got, "last seen 5m ago") {
		t.Errorf("external waiting presence: %q", got)
	}
	got = liveStatus(task, liveFacts{Now: now, SeatKnown: true, SeatSeen: now.Add(-30 * time.Second)})
	if !strings.Contains(got, "is here now") {
		t.Errorf("external waiting online: %q", got)
	}

	// Given back: say so, and the wait restarts from the release.
	task.Detail = "given back by @Duet"
	task.UpdatedAt = "2026-12-30T22:08:00Z"
	got = liveStatus(task, liveFacts{Now: now})
	if !strings.Contains(got, "given back by @Duet") || !strings.Contains(got, "for 2m") {
		t.Errorf("external given back: %q", got)
	}

	// Claimed, with and without a progress note.
	task.Detail = ""
	task.State = core.StateRunning
	task.StartedAt = "2026-12-30T22:05:00Z"
	task.Claim = &core.Claim{By: "k1", Name: "Duet", Until: "2026-12-30T22:25:00Z"}
	got = liveStatus(task, liveFacts{Now: now})
	if !strings.Contains(got, "@Duet claimed it and is working elsewhere") || !strings.Contains(got, "no word from it yet") {
		t.Errorf("external claimed: %q", got)
	}
	task.ProgressNotes = []core.Progress{{By: "k1", Name: "Duet", Note: "reading it now", At: "2026-12-30T22:09:00Z"}}
	got = liveStatus(task, liveFacts{Now: now})
	if !strings.Contains(got, "last said: reading it now") || !strings.Contains(got, "1m ago") {
		t.Errorf("external progress: %q", got)
	}
}

func TestLiveStatusStates(t *testing.T) {
	now := time.Date(2026, 12, 30, 22, 10, 0, 0, time.UTC)
	base := core.Task{ID: "t1", CreatedAt: "2026-12-30T22:00:00Z", UpdatedAt: "2026-12-30T22:00:00Z"}
	cases := []struct {
		name  string
		task  core.Task
		facts liveFacts
		want  string
	}{
		{"queued no held", func() core.Task { t := base; t.State = core.StateQueued; return t }(),
			liveFacts{Now: now}, "Queued, waiting for a free place for 10m"},
		{"queued held", func() core.Task {
			t := base
			t.State, t.Held, t.HeldSince = core.StateQueued, "all places on the local model are taken", "2026-12-30T22:06:00Z"
			return t
		}(), liveFacts{Now: now}, "Waiting for 4m: all places"},
		{"waiting approval", func() core.Task { t := base; t.State = core.StateWaiting; return t }(),
			liveFacts{Now: now}, "Waiting for your yes or no"},
		{"blocked question", func() core.Task {
			t := base
			t.State, t.Reason = core.StateBlocked, core.ReasonWorker
			return t
		}(), liveFacts{Now: now}, "Waiting for your answer"},
		{"thinking", func() core.Task {
			t := base
			t.State = core.StateRunning
			t.Steps = []core.Step{{N: 1, Attempts: 1, Open: true}}
			return t
		}(), liveFacts{Now: now}, "The model is thinking"},
		{"retrying", func() core.Task {
			t := base
			t.State = core.StateRunning
			t.Steps = []core.Step{{N: 1, Attempts: 3, Open: true}}
			return t
		}(), liveFacts{Now: now}, "Asking the model again (try 3)"},
		{"tool running", func() core.Task {
			t := base
			t.State = core.StateRunning
			t.Steps = []core.Step{{N: 1, Call: &core.Call{State: core.CallStarted,
				ToolRequested: core.ToolRequested{Tool: "file_read"}}}}
			return t
		}(), liveFacts{Now: now}, "Running file read"},
		{"helpers", func() core.Task { t := base; t.State = core.StateRunning; return t }(),
			liveFacts{Now: now, Children: []core.Task{
				{State: core.StateRunning}, {State: core.StateRunning},
				{State: core.StateQueued},
				{State: core.StateQueued, Spec: core.Spec{External: true}},
				{State: core.StateDone},
			}}, "Waiting on 4 helpers (2 running, 1 queued, 1 waiting to be claimed)"},
		{"halted", func() core.Task { t := base; t.State = core.StateRunning; return t }(),
			liveFacts{Now: now, Halted: true}, "Paused, because everything is stopped"},
		{"done", func() core.Task { t := base; t.State = core.StateDone; return t }(),
			liveFacts{Now: now}, "Done"},
	}
	for _, c := range cases {
		if got := liveStatus(c.task, c.facts); !strings.Contains(got, c.want) {
			t.Errorf("%s: got %q, want containing %q", c.name, got, c.want)
		}
	}
}

// The chat turn and the board row derive from the same words: an inbox
// task is never "Starting" on either.
func TestChatAndBoardExternalWaiting(t *testing.T) {
	task := core.Task{ID: "t1", State: core.StateQueued,
		CreatedAt: time.Now().Add(-3 * time.Minute).UTC().Format(time.RFC3339),
		UpdatedAt: time.Now().Add(-3 * time.Minute).UTC().Format(time.RFC3339),
		Spec:      core.Spec{Goal: "notify me", External: true, Agent: &core.ByAgent{ID: "k1", Name: "Duet", External: true}}}

	u := uiTurnOf(ChatTurn{T: task, Facts: liveFacts{SeatKnown: true}}, false)
	if !strings.Contains(u.Now, "Waiting for @Duet to claim it") {
		t.Errorf("chat turn status: %q", u.Now)
	}
	queued, _, _ := rows([]core.Task{task})
	if len(queued) != 1 || !strings.Contains(queued[0].Reason, "Waiting for @Duet to claim it") {
		t.Errorf("board row note: %+v", queued)
	}
	if st := uiStateOf(task, false); st.Word != "Waiting for @Duet to claim" {
		t.Errorf("board state word: %q", st.Word)
	}
}
