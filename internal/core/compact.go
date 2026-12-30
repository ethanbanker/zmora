package core

import (
	"encoding/json"
	"errors"
)

// Compacted stands for all events of a task that ended long ago. It takes the
// place of the first of them, so whatever refers to the task still comes after it.
// The events themselves are in an archive.
type Compacted struct {
	Task  Task      `json:"task"`
	Calls []CallSum `json:"calls,omitempty"`
	// Signals is what the learning loop had noted, in its own format.
	Signals json.RawMessage `json:"signals,omitempty"`
	// Outcome is what the skill library had counted for it.
	Outcome string `json:"outcome,omitempty"`
	// Reused are the skills it read for itself mid-task (skill_list), which
	// its pins do not name; the tally keeps counting them after compaction.
	Reused []SkillPin `json:"reused,omitempty"`
}

// CallSum adds up model calls that share everything the cost report shows.
type CallSum struct {
	TS        string  `json:"ts"` // of the first
	Tier      string  `json:"tier"`
	Model     string  `json:"model"`
	Provider  string  `json:"provider,omitempty"`
	Billing   string  `json:"billing,omitempty"`
	State     string  `json:"state"`
	Calls     int     `json:"calls"`
	TokensIn  int     `json:"tokens_in"`
	TokensOut int     `json:"tokens_out"`
	CostUSD   float64 `json:"cost_usd"`
	LatencyMS int64   `json:"latency_ms"`
	// The most that calls of unknown cost can have cost.
	ReservedUSD float64 `json:"reserved_usd,omitempty"`
	// EstimatedCalls is how many of these calls had estimated usage.
	EstimatedCalls int `json:"estimated_calls,omitempty"`
}

// Archive says where a task's own events are.
type Archive struct {
	File   string `json:"file"`
	Offset int64  `json:"offset"`
	Size   int64  `json:"size"`
	Events int    `json:"events"`
}

// Compact is the task without its steps, or false if something may still happen
// to it.
func Compact(t Task, a Archive) (Task, bool) {
	if !t.Terminal() || Active(t) || t.Archive != nil {
		return t, false
	}
	t.PastSteps, t.PastDoubt = len(t.Steps), Unconfirmed(t)
	t.Archive, t.Steps, t.AttemptStart = &a, nil, 0
	t.Tools, t.Ask, t.Given, t.Spec.Remembered, t.Spec.Noted, t.Asides = nil, nil, Given{}, "", "", nil
	if t.Spec.Job != nil { // what it read is kept elsewhere; which records it read is not
		j := Job{Kind: t.Spec.Job.Kind}
		for _, it := range t.Spec.Job.Items {
			j.Items = append(j.Items, JobItem{ID: it.ID, Ref: it.Ref})
		}
		t.Spec.Job = &j
	}
	return t, true
}

// StepCount includes the steps that are only in the archive.
func StepCount(t Task) int { return t.PastSteps + len(t.Steps) }

func applyCompacted(t *Task, ev Event, replay bool) error {
	if t.ID != "" {
		return errors.New("the task's own events are still in the log")
	}
	p, err := decode[Compacted](ev)
	if err != nil {
		return err
	}
	if p.Task.ID != ev.TaskID || p.Task.Profile != ev.Profile || !p.Task.Terminal() || p.Task.Archive == nil || len(p.Task.Steps) > 0 {
		return errors.New("not the summary of a finished task")
	}
	if replay {
		p.Task.Spec = MigrateSpec(p.Task.Spec)
	}
	p.Task.Tier, p.Task.Raise = NormalizeTier(p.Task.Tier), NormalizeTier(p.Task.Raise)
	*t = p.Task
	return nil
}

// Same reports whether two states are equal, for checking a summary against what
// it replaces.
func Same(a, b Task) bool {
	x, err1 := json.Marshal(a)
	y, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && string(x) == string(y)
}
