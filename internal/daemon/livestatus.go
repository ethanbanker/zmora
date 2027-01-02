package daemon

import (
	"cmp"
	"fmt"
	"strings"
	"time"

	"zmora/internal/core"
)

// Live status: the one sentence that says what a task is actually doing
// right now. Every surface that shows a task in progress — the chat turn,
// the board row, the task page — derives its words here, from the task's
// real state, so no surface can call an inbox task "Starting" or a task
// waiting on helpers "Working on it" while another surface knows better.
//
// A generic word is only allowed when nothing more specific is true.

type liveFacts struct {
	Now      time.Time
	Halted   bool
	Children []core.Task // its smaller tasks, if the caller has them
	// SeatSeen is when an external agent was last seen polling or
	// heartbeating; SeatKnown says the caller looked. A zero SeatSeen
	// with SeatKnown means it has never been seen.
	SeatSeen  time.Time
	SeatKnown bool
}

func (f liveFacts) now() time.Time { return cmp.Or(f.Now, time.Now()) }

// liveFactsOf gathers what the engine knows around a task: its children
// and, for external work, when its agent was last seen.
func (e *Engine) liveFactsOf(t core.Task, all []core.Task, halted bool) liveFacts {
	f := liveFacts{Now: time.Now(), Halted: halted}
	for _, c := range all {
		if c.Spec.ParentID == t.ID {
			f.Children = append(f.Children, c)
		}
	}
	if t.Spec.External && t.Spec.Agent != nil && e.agentsAll != nil {
		for _, k := range e.agentsAll() {
			if k.ID == t.Spec.Agent.ID {
				f.SeatSeen, f.SeatKnown = e.seatSeenAt(k), true
				break
			}
		}
	}
	return f
}

// seatSeenAt is when a seat was last seen: polling or heartbeating its
// inbox, or using its key, whichever is later. Zero: never.
func (e *Engine) seatSeenAt(k APIKey) time.Time {
	e.mu.Lock()
	at := e.seenAgent[k.ID]
	e.mu.Unlock()
	if used := atTime(k.Used); used.After(at) {
		at = used
	}
	return at
}

func agentName(t core.Task) string {
	if t.Claim != nil && t.Claim.Name != "" {
		return "@" + t.Claim.Name
	}
	if t.Spec.Agent != nil && t.Spec.Agent.Name != "" {
		return "@" + t.Spec.Agent.Name
	}
	return "the agent"
}

// waitedFor says how long, once it is long enough to be the story.
func waitedFor(since string, now time.Time) string {
	t := at(since)
	if t.IsZero() {
		return ""
	}
	if d := now.Sub(t); d >= 45*time.Second {
		return " for " + uiSpan(d)
	}
	return ""
}

func liveStatus(t core.Task, f liveFacts) string {
	now := f.now()
	if t.Terminal() {
		switch t.State {
		case core.StateDone:
			return "Done"
		case core.StateFailed:
			return "Failed"
		default:
			return "Ended early"
		}
	}
	// External work first: its state words (queued/running) describe the
	// inbox, not a model here, and the emergency stop does not pause an
	// agent that lives elsewhere.
	if t.Spec.External {
		return externalStatus(t, f, now)
	}
	if f.Halted {
		return "Paused, because everything is stopped"
	}
	switch t.State {
	case core.StateWaiting:
		return "Waiting for your yes or no"
	case core.StateBlocked:
		switch {
		case t.Reason == core.ReasonWorker:
			return "Waiting for your answer"
		case !core.Settled(t):
			return "Handing it to a stronger model"
		default:
			s := "Stopped: " + uiLower(uiStuckOf(t).Title)
			if t.Detail != "" {
				s += " — " + uiLine(160, Visible(t.Detail))
			}
			return s
		}
	case core.StateQueued:
		if t.Held != "" {
			return "Waiting" + waitedFor(cmp.Or(t.HeldSince, t.CreatedAt), now) + ": " + uiLine(200, uiLower(t.Held))
		}
		return "Queued, waiting for a free place" + waitedFor(t.CreatedAt, now)
	case core.StateRunning:
		return runningStatus(t, f, now)
	}
	return "Working on it"
}

func externalStatus(t core.Task, f liveFacts, now time.Time) string {
	name := agentName(t)
	if t.State == core.StateBlocked && t.Reason == core.ReasonPerson {
		return name + " asked: " + uiLine(200, Visible(t.Detail)) + " — waiting for your answer"
	}
	if t.Claim == nil {
		s := "Waiting for " + name + " to claim it" + waitedFor(cmp.Or(t.UpdatedAt, t.CreatedAt), now)
		if t.Detail != "" { // given back, or its lease ran out
			s += " (" + uiLine(160, uiLower(Visible(t.Detail))) + ")"
		}
		if f.SeatKnown {
			switch {
			case f.SeatSeen.IsZero():
				s += " — " + name + " has not been seen yet"
			case now.Sub(f.SeatSeen) < seatSeenFor:
				s += " — " + name + " is here now"
			default:
				s += " — " + name + " was last seen " + uiSpan(now.Sub(f.SeatSeen)) + " ago"
			}
		}
		return s
	}
	s := name + " claimed it and is working elsewhere"
	if n := len(t.ProgressNotes); n > 0 {
		p := t.ProgressNotes[n-1]
		s += " — last said: " + uiLine(160, Visible(p.Note))
		if p.At != "" {
			s += " (" + uiSpan(now.Sub(at(p.At))) + " ago)"
		}
	} else {
		s += waitedFor(t.StartedAt, now) + ", no word from it yet"
	}
	return s
}

func runningStatus(t core.Task, f liveFacts, now time.Time) string {
	if t.Held != "" {
		return "Waiting" + waitedFor(cmp.Or(t.HeldSince, t.UpdatedAt), now) + ": " + uiLine(200, uiLower(t.Held))
	}
	// Helpers it is waiting on, by their real states.
	if s := helpersStatus(t, f); s != "" {
		return s
	}
	var step *core.Step
	if n := len(t.Steps); n > 0 {
		step = &t.Steps[n-1]
	}
	if step != nil {
		var running, asked []string
		for _, c := range step.Calls() {
			if c == nil {
				continue
			}
			switch c.State {
			case core.CallStarted:
				running = append(running, toolWords(c.Tool))
			case core.CallRequested:
				if c.Approval == nil || c.Approval.Decision != "" {
					asked = append(asked, toolWords(c.Tool))
				}
			}
		}
		if len(running) > 0 {
			return "Running " + strings.Join(running, ", ")
		}
		if len(asked) > 0 {
			return "About to run " + strings.Join(asked, ", ")
		}
		if step.Open {
			s := "The model is thinking"
			if step.Attempts > 1 {
				s = fmt.Sprintf("Asking the model again (try %d)", step.Attempts)
			}
			if t.StoodIn != "" {
				s += " — " + uiLine(120, uiLower(Visible(t.StoodIn)))
			}
			return s
		}
		if len(step.Children) > len(step.Returned) {
			return fmt.Sprintf("Waiting on %s", uiCount(len(step.Children)-len(step.Returned), "helper"))
		}
	}
	if t.Escalations > 0 && t.TierReason != "" {
		return "Working on it with a stronger model"
	}
	return "Working on it"
}

// helpersStatus counts open smaller tasks. Empty when none are open, so
// the caller falls through to what the task itself is doing.
func helpersStatus(t core.Task, f liveFacts) string {
	var run, queued, waiting, external int
	for _, c := range f.Children {
		if c.Terminal() {
			continue
		}
		switch {
		case c.Spec.External && c.Claim == nil:
			external++
		case c.State == core.StateRunning:
			run++
		case c.State == core.StateQueued:
			queued++
		default:
			waiting++
		}
	}
	open := run + queued + waiting + external
	if open == 0 {
		return ""
	}
	parts := []string{}
	if run > 0 {
		parts = append(parts, fmt.Sprintf("%d running", run))
	}
	if queued > 0 {
		parts = append(parts, fmt.Sprintf("%d queued", queued))
	}
	if external > 0 {
		parts = append(parts, fmt.Sprintf("%d waiting to be claimed", external))
	}
	if waiting > 0 {
		parts = append(parts, fmt.Sprintf("%d waiting", waiting))
	}
	return fmt.Sprintf("Waiting on %s (%s)", uiCount(open, "helper"), strings.Join(parts, ", "))
}

// toolWords names a tool the way a person would say it.
func toolWords(tool string) string {
	if tool == "" {
		return "a tool"
	}
	return strings.ReplaceAll(tool, "_", " ")
}
