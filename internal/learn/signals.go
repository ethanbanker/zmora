package learn

import (
	"cmp"
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"zmora/internal/core"
	"zmora/internal/skill"
)

// Signal classes.
const (
	GateRefused  = "gate refused"
	CheckFailed  = "verification failed"
	TaskFailed   = "task failed"
	MovedUp      = "escalated"
	Denied       = "denied by a person"
	Edited       = "edited by a person"
	OverBudget   = "budget stop"
	OutsideScope = "wrote outside scope"
	// Worked is not a failure: it is the evidence a skill drafted from work
	// that succeeded names. It is tracked apart from signals, so the trouble
	// finder never counts successes as problems.
	Worked = "worked"
)

// occurrence is one signal in the log.
type occurrence struct {
	ts, profile, task   string
	class, reason, tier string
	skills              []string // hashes the task ran with
}

// kept is an occurrence in the summary of an old task.
type kept struct {
	TS     string   `json:"ts"`
	Class  string   `json:"class"`
	Reason string   `json:"reason"`
	Tier   string   `json:"tier"`
	Skills []string `json:"skills,omitempty"`
}

// Noted is what the summary of an old task has to carry, so that counts stay the
// same once its events are gone from the log.
func (s *State) Noted(task string) json.RawMessage {
	var out []kept
	for _, o := range s.signals {
		if o.task == task {
			out = append(out, kept{o.ts, o.class, o.reason, o.tier, o.skills})
		}
	}
	if out == nil {
		return nil
	}
	return js(out)
}

// track is what later events of a running task do not repeat.
type track struct {
	tier   string
	skills []string
	calls  map[string]string // call id -> tool
}

// Signal is a class of failure and how often it happened. Reasons are grouped with
// their numbers and quoted parts blanked out.
type Signal struct {
	Class  string
	Reason string
	Tier   string
	Skill  string // name@version, or empty for tasks without a skill
	Hash   string
	Count  int
	Tasks  []string // where, in log order
}

func (s *State) signal(ev core.Event) (func(), error) {
	nothing := func() {}
	if ev.Type == core.EvTaskCreated {
		return func() { s.tasks[ev.TaskID] = &track{calls: map[string]string{}} }, nil
	}
	if ev.Type == core.EvTaskCompacted {
		p, err := decode[core.Compacted](ev)
		if err != nil {
			return nil, err
		}
		var ks []kept
		if len(p.Signals) > 0 {
			if err := json.Unmarshal(p.Signals, &ks); err != nil {
				return nil, err
			}
		}
		return func() {
			if p.Outcome == skill.Passed {
				s.done[ev.Profile+"\x00"+ev.TaskID] = true
			}
			for _, k := range ks {
				s.signals = append(s.signals, occurrence{k.TS, ev.Profile, ev.TaskID, k.Class, k.Reason, k.Tier, k.Skills})
			}
		}, nil
	}
	if ev.Type == core.EvTaskCompleted {
		return func() { s.done[ev.Profile+"\x00"+ev.TaskID] = true }, nil
	}
	if ev.Type == skill.EvReused {
		// No task id on the event; the payload names the task.
		p, err := decode[skill.Reused](ev)
		t := s.tasks[p.Task]
		if err != nil || t == nil {
			return nothing, err
		}
		return func() {
			if !slices.Contains(t.skills, p.Hash) {
				t.skills = append(t.skills, p.Hash)
			}
		}, nil
	}
	t := s.tasks[ev.TaskID]
	if t == nil {
		return nothing, nil
	}
	note := func(class string, reasons ...string) (func(), error) {
		return func() {
			for _, r := range reasons {
				s.signals = append(s.signals, occurrence{ev.TS, ev.Profile, ev.TaskID, class, blank(r), t.tier, t.skills})
			}
		}, nil
	}
	switch ev.Type {
	case core.EvTaskDispatched:
		p, err := decode[core.Dispatched](ev)
		return func() { t.tier = core.NormalizeTier(p.Tier) }, err
	case skill.EvAttached:
		p, err := decode[skill.Attached](ev)
		return func() {
			for _, x := range p.Skills {
				t.skills = append(t.skills, x.Hash)
			}
		}, err
	case core.EvToolRequested:
		p, err := decode[core.ToolRequested](ev)
		return func() { t.calls[p.CallID] = p.Tool }, err
	case core.EvToolFinished:
		p, err := decode[core.ToolFinished](ev)
		if err != nil || len(p.Refused) == 0 {
			return nothing, err
		}
		return note(OutsideScope, t.calls[p.CallID])
	case core.EvGateRefused:
		p, err := decode[core.GateRefused](ev)
		if err != nil {
			return nil, err
		}
		return note(GateRefused, p.Reasons...)
	case core.EvAttemptFailed:
		return note(CheckFailed, "the brief's own check did not pass")
	case core.EvTaskFailed:
		p, err := decode[core.Failed](ev)
		if err != nil {
			return nil, err
		}
		return note(TaskFailed, p.Reason)
	case core.EvBudgetExceeded:
		p, err := decode[core.Blocked](ev)
		if err != nil {
			return nil, err
		}
		return note(OverBudget, p.Detail)
	case core.EvTaskEscalated:
		p, err := decode[core.Escalated](ev)
		if err != nil {
			return nil, err
		}
		do, _ := note(MovedUp, p.Reason) // at the tier it left
		return func() { do(); t.tier = core.NormalizeTier(p.To) }, nil
	case core.EvApprovalDecided:
		p, err := decode[core.Decided](ev)
		switch {
		case err != nil:
			return nil, err
		case p.Decision == core.Deny:
			return note(Denied, t.calls[p.CallID])
		case len(p.Input) > 0:
			return note(Edited, t.calls[p.CallID])
		}
	}
	return nothing, nil
}

var (
	quotedRE = regexp.MustCompile("\"[^\"]*\"|`[^`]*`")
	numberRE = regexp.MustCompile(`[0-9]+(\.[0-9]+)?`)
)

// blank removes what differs between two cases of the same problem.
func blank(s string) string {
	s = quotedRE.ReplaceAllString(strings.Join(strings.Fields(s), " "), "*")
	s = numberRE.ReplaceAllString(s, "#")
	if len(s) > 120 {
		s = strings.ToValidUTF8(s[:120], "") + "..."
	}
	return s
}

func (s *State) seen(profile, task, class string) bool {
	return slices.ContainsFunc(s.signals, func(o occurrence) bool { return o.profile == profile && o.task == task && o.class == class })
}

// Signals counts a profile's failures since a time (RFC 3339, or empty for all) and
// returns those seen in at least minTasks different tasks, most frequent first. A
// task that ran two skills counts for both: the log cannot say which one it was.
func (s *State) Signals(profile, since string, minTasks int) []Signal {
	type key struct{ class, reason, tier, hash string }
	by := map[key]*Signal{}
	for _, o := range s.signals {
		if o.profile != profile || o.ts < since {
			continue
		}
		skills := o.skills
		if len(skills) == 0 {
			skills = []string{""}
		}
		for _, h := range skills {
			k := key{o.class, o.reason, o.tier, h}
			g := by[k]
			if g == nil {
				g = &Signal{Class: o.class, Reason: o.reason, Tier: o.tier, Hash: h}
				if e, ok := s.lib.ByHash(profile, h); ok {
					g.Skill = e.Ref()
				}
				by[k] = g
			}
			g.Count++
			if !slices.Contains(g.Tasks, o.task) {
				g.Tasks = append(g.Tasks, o.task)
			}
		}
	}
	var out []Signal
	for _, g := range by {
		if len(g.Tasks) >= minTasks {
			out = append(out, *g)
		}
	}
	slices.SortFunc(out, func(a, b Signal) int {
		return cmp.Or(cmp.Compare(len(b.Tasks), len(a.Tasks)), cmp.Compare(b.Count, a.Count),
			strings.Compare(a.Class+a.Reason+a.Tier+a.Hash, b.Class+b.Reason+b.Tier+b.Hash))
	})
	return out
}
