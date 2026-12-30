package daemon

import (
	"slices"

	"zmora/internal/core"
)

// Delegation measurement (Dec 30 gap audit, gap 2): the old orchestrator
// chain ran 0 calls and the chat tier (then "worker") did helper-shaped work
// itself for 32–42s before delegating. Whether delegate-first guidance
// (and, if the person chooses it, an orchestrator-chain flip — their config,
// never changed here; see docs/DELEGATION-TRIAL.md) actually moves that
// is a number, not an impression: platform reports, over the most
// recent tasks that could delegate, how many did, and what the parent
// spent before its first delegate.

type delegationStats struct {
	Window              int     `json:"window"` // tasks counted, most recent first
	Tasks               int     `json:"tasks"`  // tasks that could delegate
	Delegated           int     `json:"delegated"`
	Rate                float64 `json:"rate"` // delegated / tasks
	Helpers             int     `json:"helpers"`
	OrchestratorTasks   int     `json:"orchestrator_tasks"`
	ParentStepsBefore   float64 `json:"avg_parent_tool_steps_before_first_delegate"`
	ParentTokensBefore  float64 `json:"avg_parent_tokens_in_before_first_delegate"`
	ParentSecondsBefore float64 `json:"avg_parent_seconds_before_first_delegate"`
}

func (e *Engine) delegationStats(person string) delegationStats {
	tasks := e.Tasks()
	slices.SortFunc(tasks, func(a, b core.Task) int {
		if a.CreatedAt != b.CreatedAt {
			if a.CreatedAt > b.CreatedAt {
				return -1
			}
			return 1
		}
		return 0
	})
	var st delegationStats
	var steps, tokens, measured int
	var millis int64
	for _, t := range tasks {
		if st.Tasks >= 100 {
			break
		}
		if t.Profile != person && !e.ownerPerson(person) {
			continue
		}
		// Only work that could hand out: no jobs, no small-tier leaves.
		if t.Spec.Job != nil || core.Small(t.Tier) && !t.Spec.Chat {
			continue
		}
		if core.ToolProblem(t, "delegate") != "" {
			continue
		}
		st.Tasks++
		if t.Tier == core.TierOrchestrator {
			st.OrchestratorTasks++
		}
		own, tok := 0, 0
		var ms int64
		for _, s := range t.Steps {
			if len(s.Children) > 0 {
				st.Delegated++
				for _, c := range s.Children {
					if c.ID != "" {
						st.Helpers++
					}
				}
				steps += own
				tokens += tok
				millis += ms
				measured++
				break
			}
			if s.Response != nil {
				tok += s.Response.Usage.TokensIn
				ms += s.Response.Usage.LatencyMS
				if s.Response.Action.Kind == core.ActTool {
					own++
				}
			}
		}
	}
	st.Window = st.Tasks
	if st.Tasks > 0 {
		st.Rate = float64(st.Delegated) / float64(st.Tasks)
	}
	if st.Delegated > 0 {
		st.ParentStepsBefore = float64(steps) / float64(st.Delegated)
		st.ParentTokensBefore = float64(tokens) / float64(st.Delegated)
	}
	if measured > 0 {
		// Model-call time only; tool time between calls is not in it.
		st.ParentSecondsBefore = float64(millis) / 1000 / float64(measured)
	}
	return st
}

// promptFirstCall is the last first call's body composition per tier:
// what a trivial task actually pays before its brief, by injector.
func (e *Engine) promptFirstCall() map[string]any {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := map[string]any{}
	for tier, c := range e.promptFirst {
		out[tier] = c
	}
	return out
}
