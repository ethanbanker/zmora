package daemon

import (
	"fmt"

	"zmora/internal/core"
	"zmora/internal/model"
	"zmora/internal/store"
)

// The yardstick: Claude Sonnet 5.5, dollars for a million tokens read and written, by
// Anthropic's price list of 2026-12-27.
const yardName, yardIn, yardOut = "Claude Sonnet", 2.0, 10.0

// Saved compares what finished work cost with the same reading and writing all done by
// the yardstick, with each step read anew. An attempt that was given up, a small job on
// the side and a task that did not finish count as cost and never as something saved.
type Saved struct {
	Tasks           int
	In, Out         int // what the yardstick is held against
	Local           float64
	Yard, Cost, USD float64
	EstimatedCalls  int // calls behind these sums whose usage was estimated, not measured
}

// saved adds up the finished tasks show picks, each with its helpers.
func (e *Engine) saved(show func(core.Task) bool) (Saved, error) {
	calls, err := e.store.TaskCalls()
	return savedBy(calls, e.Tasks(), show), err
}

func savedBy(calls []store.TaskCalls, tasks []core.Task, show func(core.Task) bool) (s Saved) {
	all := map[string]core.Task{}
	for _, t := range tasks {
		all[t.ID] = t
	}
	in := map[string]bool{} // by the task somebody asked for
	root := func(t core.Task) core.Task {
		for range len(all) {
			p, ok := all[t.Spec.ParentID]
			if !ok {
				break
			}
			t = p
		}
		return t
	}
	for _, c := range calls {
		t, ok := all[c.Task]
		if !ok || t.Spec.Job != nil {
			continue
		}
		r := root(t)
		if r.State != core.StateDone || !show(r) {
			continue
		}
		in[r.ID] = true
		s.Cost += c.CostUSD
		s.EstimatedCalls += c.EstimatedCalls
		if c.State != "ok" || t.State != core.StateDone || c.Tier != t.Tier {
			continue
		}
		s.In, s.Out = s.In+c.TokensIn, s.Out+c.TokensOut
		usd := (float64(c.TokensIn)*yardIn + float64(c.TokensOut)*yardOut) / 1e6
		s.Yard += usd
		if c.Billing == model.Free {
			s.Local += usd
		}
	}
	s.Tasks, s.USD = len(in), s.Yard-s.Cost
	return s
}

// How is the sum, so that anybody can do it again.
func (s Saved) How() string {
	how := fmt.Sprintf("%s tokens read and %s written would cost %s on %s, at $%g and $%g a million and with every step read anew. It cost %s.",
		uiNum(s.In), uiNum(s.Out), uiUSD(s.Yard), yardName, yardIn, yardOut, uiUSD(s.Cost))
	if s.EstimatedCalls > 0 {
		how += fmt.Sprintf(" Includes %d call(s) whose provider reported no usage, so those tokens and costs are estimated, not measured.", s.EstimatedCalls)
	}
	return how
}

// Against names what it is compared with.
func (Saved) Against() string { return yardName }

// Said is the headline.
func (s Saved) Said() string {
	if s.USD < 0 {
		return uiUSD(-s.USD) + " more"
	}
	return uiUSD(s.USD)
}
