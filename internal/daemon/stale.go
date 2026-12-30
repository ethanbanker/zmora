package daemon

import (
	"context"
	"time"

	"zmora/internal/core"
)

// Stale blocked tasks (core/stale.go): a block whose cause is the
// infrastructure — model unavailable, hand unreachable, cut off — is retried
// by itself a bounded number of times and then expired, with the reason in
// the record. Dec 29: 15 such probes sat blocked forever after the provider
// was fixed. Blocks that need a person are never touched here.

// sweepStaleBlocked applies core.StaleBlocked to every blocked task, age
// counted from when it last changed (its block). It returns how many it
// resolved.
func (e *Engine) sweepStaleBlocked(ctx context.Context, now time.Time) int {
	n := 0
	for _, t := range e.Tasks() {
		if t.State != core.StateBlocked {
			continue
		}
		age := int64(now.Sub(at(t.UpdatedAt)).Seconds())
		action, why := core.StaleBlocked(t, age)
		if action == "" {
			continue
		}
		if action == core.ResolveRetry && e.orphaned(t) {
			// Nobody is waiting for it; retrying would run work no one
			// collects. Expire it instead, saying so.
			action, why = core.ResolveFail, why+"; nobody is waiting for it any more"
		}
		if err := e.Resolve(ctx, t.ID, core.Resolved{Decision: action, By: "zmora", Note: why}); err != nil {
			continue // changed under us, or a writer conflict: next sweep looks again
		}
		n++
	}
	return n
}

// watchStale sweeps for stale blocked tasks while Zmora runs.
func (e *Engine) watchStale(ctx context.Context) error {
	for {
		e.sweepStaleBlocked(ctx, time.Now())
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(time.Minute):
		}
	}
}

// staleNote is the board's visible state of a transiently blocked task.
func staleNote(t core.Task) string {
	if t.State != core.StateBlocked {
		return ""
	}
	return core.StaleNote(t, int64(time.Since(at(t.UpdatedAt)).Seconds()))
}
