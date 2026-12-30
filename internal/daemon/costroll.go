package daemon

import (
	"fmt"
	"slices"
	"sort"
	"time"

	"zmora/internal/core"
)

// Cost controls a person can see before and while money goes: what a task
// usually costs here (before starting one), who and which project the
// last month went to, and a warning before the daily cap is used up —
// not only the notice after it is (EvSpendStopped).

// CostRollup is one line of "where it went": a person or a project.
type CostRollup struct {
	Kind      string // "person" or "project"
	Name      string
	Tasks     int
	ListUSD   float64 // at list price, helpers included; only metered work is billed
	Estimated bool
}

// costRollups adds up root tasks created since `since`, by person and by
// project. Helpers are not counted again: their cost is already in their
// root task's ChildCost. A task in no project counts only for its person.
func costRollups(tasks []core.Task, since string, sees func(string) bool, projectName func(core.Task) string) []CostRollup {
	byKey := map[string]*CostRollup{}
	add := func(kind, name string, t core.Task) {
		if name == "" {
			return
		}
		k := kind + "\x00" + name
		r := byKey[k]
		if r == nil {
			r = &CostRollup{Kind: kind, Name: name}
			byKey[k] = r
		}
		r.Tasks++
		r.ListUSD += t.Usage.CostUSD + t.ChildCost
		r.Estimated = r.Estimated || t.Usage.Estimated || t.ChildEstimated
	}
	for _, t := range tasks {
		if t.Spec.ParentID != "" || t.CreatedAt < since || !sees(t.Profile) {
			continue
		}
		add("person", t.Profile, t)
		if t.Spec.Project != "" {
			add("project", projectName(t), t)
		}
	}
	var out []CostRollup
	for _, r := range byKey {
		out = append(out, *r)
	}
	slices.SortFunc(out, func(a, b CostRollup) int {
		if a.Kind != b.Kind {
			if a.Kind == "person" { // people first
				return -1
			}
			return 1
		}
		if a.ListUSD != b.ListUSD {
			if a.ListUSD > b.ListUSD {
				return -1
			}
			return 1
		}
		if a.Name < b.Name {
			return -1
		}
		return 1
	})
	return out
}

// taskEstimate is what a new task usually costs here, from finished root
// tasks of the last month: the middle one and the dearer end. It is a
// guide before starting, never a promise; the caps are the promise.
type taskEstimate struct {
	Tasks     int
	MedianUSD float64
	HighUSD   float64 // nine of ten finished tasks cost this or less
	FreeShare int     // percent that cost nothing at list price
}

func estimateFrom(tasks []core.Task, since string, sees func(string) bool) taskEstimate {
	var costs []float64
	for _, t := range tasks {
		if t.Spec.ParentID != "" || t.Spec.Chat || t.CreatedAt < since || !sees(t.Profile) {
			continue
		}
		if t.State != core.StateDone && t.State != core.StateFailed {
			continue
		}
		costs = append(costs, t.Usage.CostUSD+t.ChildCost)
	}
	if len(costs) == 0 {
		return taskEstimate{}
	}
	sort.Float64s(costs)
	free := 0
	for _, c := range costs {
		if c == 0 {
			free++
		}
	}
	at := func(f float64) float64 {
		i := int(f * float64(len(costs)-1))
		return costs[i]
	}
	return taskEstimate{Tasks: len(costs), MedianUSD: at(0.5), HighUSD: at(0.9),
		FreeShare: free * 100 / len(costs)}
}

// Words is the estimate as a person reads it before starting a task, or
// "" when there is not enough history to say anything honest.
func (e taskEstimate) Words() string {
	if e.Tasks < 5 {
		return ""
	}
	if e.HighUSD == 0 {
		return fmt.Sprintf("The last %d tasks here all ran for free, on local or subscription models. A task that needs a pay-per-use model still asks against your daily budget.", e.Tasks)
	}
	s := fmt.Sprintf("A task here usually costs about $%.2f at list price; nine of ten finished under $%.2f (last %d tasks, helpers included).", e.MedianUSD, e.HighUSD, e.Tasks)
	if e.FreeShare > 0 {
		s += fmt.Sprintf(" %d%% ran for free.", e.FreeShare)
	}
	return s + " Only pay-per-use work is billed; your daily budget is the hard limit."
}

// nearCap is the share of a daily budget at which its person is warned,
// once a day, before it is used up.
const nearCap = 0.8

func spendNearKey(profile string, t time.Time) string {
	return "spendnear " + profile + t.Local().Format(" 2006-01-02")
}

// tellNearCap warns once a day when today's metered spend, with the call
// about to be made, reaches nearCap of the daily budget but has not used
// it up. The used-up notice stays EvSpendStopped's.
func (e *Engine) tellNearCap(profile string, spent, callUSD, capUSD float64) error {
	if capUSD <= 0 || spent+callUSD < nearCap*capUSD || spent >= capUSD {
		return nil
	}
	e.mu.Lock()
	told := e.told[spendNearKey(profile, time.Now())]
	e.mu.Unlock()
	if told {
		return nil
	}
	why := fmt.Sprintf("$%.2f of today's $%.2f budget is used. When it is used up, pay-per-use work stops for today; local and subscription work goes on.", spent, capUSD)
	return e.commit(core.EvSpendNear, profile, "", map[string]string{"why": why})
}
