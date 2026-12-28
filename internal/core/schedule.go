package core

import (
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
}

type ScheduleRan struct {
	ID     string `json:"id"`
	Due    string `json:"due"`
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
	SpentUSD  float64  `json:"spent_usd"`
	CapUSD    float64  `json:"cap_usd"`
	LogMB     float64  `json:"log_mb"`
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
		s += fmt.Sprintf(" Spent today: $%.2f of $%.2f.", h.SpentUSD, h.CapUSD)
	}
	if h.Week != "" {
		s += " " + h.Week
	}
	return s + fmt.Sprintf(" Log: %.1f MB.", h.LogMB)
}
