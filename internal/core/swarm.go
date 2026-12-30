package core

import "fmt"

// Swarm concurrency. Measured Dec 29: execution concurrency was 4 while the
// delegation cap was 8, so helpers ran in two waves for no reason, and a
// delegation of 12 was refused mid-call, forcing an extra orchestrator round
// to re-ask for the rest. Execution concurrency and admission are different
// things: admit the batch, run ExecutionConcurrency at a time, queue the
// rest visibly instead of refusing them.
const (
	// DefaultExecutionConcurrency is how many helpers run at once when
	// nothing is configured. A configured value is respected as-is.
	DefaultExecutionConcurrency = 8
	// MaxExecutionConcurrency bounds a configured value, so a typo cannot
	// ask a local server for hundreds of parallel calls.
	MaxExecutionConcurrency = 32
	// MaxLiveChildren bounds admitted helpers of one parent, running and
	// queued together. Beyond it a delegation degrades with a clear
	// refusal for the excess only, never for the whole batch.
	MaxLiveChildren = 32
)

// ExecutionConcurrency resolves a configured concurrency: unset means the
// default, a set value is respected, an absurd one is clamped.
func ExecutionConcurrency(configured int) int {
	switch {
	case configured <= 0:
		return DefaultExecutionConcurrency
	case configured > MaxExecutionConcurrency:
		return MaxExecutionConcurrency
	}
	return configured
}

// Delegation is how one delegate call of batch helpers is admitted, given
// live helpers already running or queued and the configured concurrency.
type Delegation struct {
	Admit  int // start now
	Queue  int // admitted, start as slots free
	Refuse int // beyond MaxLiveChildren; only these are refused
	Note   string
}

// PlanDelegation admits a batch without a hard refusal at the concurrency
// cap: what does not fit now queues. Only a batch that would take the parent
// past MaxLiveChildren live helpers has an excess, and the note says exactly
// what happened so the orchestrator does not need another round to learn it.
func PlanDelegation(live, configuredConcurrency, batch int) Delegation {
	if batch <= 0 {
		return Delegation{}
	}
	conc := ExecutionConcurrency(configuredConcurrency)
	room := max(0, conc-live)
	d := Delegation{Admit: min(batch, room)}
	rest := batch - d.Admit
	d.Queue = min(rest, max(0, MaxLiveChildren-live-d.Admit))
	d.Refuse = rest - d.Queue
	switch {
	case d.Refuse > 0:
		d.Note = fmt.Sprintf("%d helpers start now and %d are queued (%d at a time); %d were not admitted because %d live helpers is the most one task may have. Delegate the rest when some finish.",
			d.Admit, d.Queue, conc, d.Refuse, MaxLiveChildren)
	case d.Queue > 0:
		d.Note = fmt.Sprintf("%d helpers start now and %d are queued, starting as slots free (%d at a time); none were refused.",
			d.Admit, d.Queue, conc)
	default:
		d.Note = fmt.Sprintf("all %d helpers start now (%d at a time).", d.Admit, conc)
	}
	return d
}

// Waves is the size of each successive wave when batch helpers run at the
// configured concurrency: 12 helpers at the default run as 8, then 4.
func Waves(batch, configuredConcurrency int) []int {
	conc := ExecutionConcurrency(configuredConcurrency)
	var out []int
	for batch > 0 {
		n := min(batch, conc)
		out = append(out, n)
		batch -= n
	}
	return out
}
