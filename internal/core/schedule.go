package core

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
)

const (
	RunsTask      = "task"
	RunsHeartbeat = "heartbeat"
	RunsMemory    = "memory"   // merge old episodes, then read the new ones for facts
	RunsTrouble   = "trouble"  // look at what keeps going wrong
	RunsReminder  = "reminder" // tell the person something; no model is asked
)

// Schedule makes a task, or a heartbeat, whenever its cron expression is due.
type Schedule struct {
	ID      string          `json:"id"`
	Profile string          `json:"-"` // from the event
	Name    string          `json:"name"`
	Cron    string          `json:"cron"`
	Zone    string          `json:"zone,omitempty"`
	Kind    string          `json:"kind"`
	Brief   json.RawMessage `json:"brief,omitempty"`
	Enabled bool            `json:"enabled"`
	Text    string          `json:"text,omitempty"` // what a reminder says
	Once    string          `json:"once,omitempty"` // of a reminder: the one time it is due, instead of Cron

	From        string `json:"-"` // due times count from here
	LastRun     string `json:"-"`
	LastTask    string `json:"-"`
	LastOutcome string `json:"-"`
	// LastKey is the idempotency key of the last run (see RunKey), folded
	// from its schedule.ran event: the same window never runs twice.
	LastKey string `json:"-"`
}

type ScheduleRan struct {
	ID  string `json:"id"`
	Due string `json:"due"`
	// Key is RunKey(ID, Due): one run per schedule per due window, however
	// often the ticker, a restart or a person asks for that window again.
	Key    string `json:"key,omitempty"`
	TaskID string `json:"task_id,omitempty"`
	// Skipped says why nothing was started.
	Skipped string `json:"skipped,omitempty"`
	// Reminds is what the person is told. Being in the same event, it is told once.
	Reminds string `json:"reminds,omitempty"`
}

// Heartbeat is a summary for one person. It is counted, not written by a model,
// so it costs nothing and cannot make anything up.
type Heartbeat struct {
	Approvals int      `json:"approvals"`
	Decisions int      `json:"decisions"`
	Held      int      `json:"held"`
	Running   int      `json:"running"`
	Queued    int      `json:"queued"`
	Done      int      `json:"done"`   // since the last heartbeat
	Failed    int      `json:"failed"` // since the last heartbeat
	Warnings  []string `json:"warnings,omitempty"`
	// SpentUSD is money paid by use today (metered only; subscription and
	// free work spend nothing as they run), against CapUSD when a daily
	// cap is set. SpentEstimated: some usage behind it was estimated.
	SpentUSD       float64 `json:"spent_usd"`
	SpentEstimated bool    `json:"spent_estimated,omitempty"`
	CapUSD         float64 `json:"cap_usd"`
	// SavedUSD is today's finished work held against the yardstick model
	// at list price (SavedAgainst), over SavedTasks tasks. It is not
	// money back and not the same sum as SpentUSD; the labels say so.
	SavedUSD     float64 `json:"saved_usd,omitempty"`
	SavedTasks   int     `json:"saved_tasks,omitempty"`
	SavedAgainst string  `json:"saved_against,omitempty"`
	LogMB        float64 `json:"log_mb"`
	// Needs names each thing above that needs a person, Told when they last heard
	// of all of them, and Again says that nothing came since, so they are not told.
	Needs []string `json:"needs,omitempty"`
	Told  string   `json:"told,omitempty"`
	Again bool     `json:"again,omitempty"`
	// Week sums up the week before, in the first heartbeat of a new one. Monday is
	// the day this week began.
	Week   string `json:"week,omitempty"`
	Monday string `json:"monday,omitempty"`
}

// Quiet: nothing here is new to a person, so nobody is told.
func (h Heartbeat) Quiet() bool {
	return h.Week == "" && (h.Again || h.Approvals+h.Decisions+len(h.Warnings) == 0)
}

func (h Heartbeat) Text() string {
	var need []string
	if h.Approvals > 0 {
		need = append(need, fmt.Sprintf("%d waiting for your approval", h.Approvals))
	}
	if h.Decisions > 0 {
		need = append(need, fmt.Sprintf("%d stopped and waiting for your decision", h.Decisions))
	}
	need = append(need, h.Warnings...)
	s := "Nothing needs you."
	if len(need) > 0 {
		s = "Needs you: " + strings.Join(need, "; ") + "."
	}
	s += fmt.Sprintf(" Since last time: %d done, %d failed. Now: %d running, %d queued", h.Done, h.Failed, h.Running, h.Queued)
	if h.Held > 0 {
		s += fmt.Sprintf(", %d held", h.Held)
	}
	s += "."
	if h.CapUSD > 0 || h.SpentUSD > 0 {
		s += fmt.Sprintf(" Paid by use today: $%.2f", h.SpentUSD)
		if h.SpentEstimated {
			s += " (includes estimated usage)"
		}
		if h.CapUSD > 0 {
			s += fmt.Sprintf(" of a $%.2f daily limit", h.CapUSD)
		}
		s += "."
	}
	if h.SavedTasks > 0 {
		against := h.SavedAgainst
		if against == "" {
			against = "the yardstick model"
		}
		if h.SavedUSD < 0 {
			s += fmt.Sprintf(" Saved: $%.2f more than the same work all on %s at list price, over %d finished task(s) today.", -h.SavedUSD, against, h.SavedTasks)
		} else {
			s += fmt.Sprintf(" Saved: $%.2f against the same work all on %s at list price, over %d finished task(s) today.", h.SavedUSD, against, h.SavedTasks)
		}
	}
	if h.Week != "" {
		s += " " + h.Week
	}
	return s + fmt.Sprintf(" Log: %.1f MB.", h.LogMB)
}

// RunKey is the idempotency key of one schedule window: the schedule and the
// due time it is running for. Measured Dec 29: the nightly memory schedule
// fanned out into 9 tasks, 8 identically titled, with nothing tying them to
// the one window that made them, so a repeat of the window could make them
// all again. Keying the run (and each task it fans out to) by schedule and
// window makes a repeat a no-op that finds the tasks already there.
func RunKey(scheduleID, due string) string {
	h := sha256.Sum256([]byte(scheduleID + "/" + due))
	return "run_" + hex.EncodeToString(h[:8])
}

// ScheduleTaskID is the deterministic id of the i-th task (from 0) a schedule
// window fans out to. The same window always names the same tasks, so
// creating one that already exists is recognisable instead of a duplicate.
func ScheduleTaskID(scheduleID, due string, i int) string {
	h := sha256.Sum256([]byte(fmt.Sprintf("%s/%s/%d", scheduleID, due, i)))
	return "t_" + hex.EncodeToString(h[:6])
}

// FanOutGoal titles the i-th of n tasks one window fans out to, so identical
// work in one run is distinguishable on the board instead of eight tasks
// with the same name. One task keeps its plain title.
func FanOutGoal(base string, i, n int) string {
	if n <= 1 {
		return base
	}
	return fmt.Sprintf("%s (%d of %d)", base, i+1, n)
}

// DedupeKeys returns the indices of the first occurrence of each key, in
// order: the fan-out a schedule window still has to create, given the
// idempotency keys of everything it wants to create. A key that repeats
// within the fan-out, or that a previous run of the window already created
// (pass those in seen), is dropped.
func DedupeKeys(keys []string, seen map[string]bool) []int {
	var out []int
	for i, k := range keys {
		if k == "" || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, i)
	}
	return out
}
