package core

import "fmt"

// Stale blocked tasks. Measured Dec 29: 15 probes blocked model_unavailable
// before a routing fix sat blocked forever; nothing retried them once the
// provider worked, and nothing expired them either. A block whose cause is
// the infrastructure, not the work or a person's decision, is retried by
// itself a bounded number of times and then expired visibly, instead of
// waiting for a person to notice each one. Blocks that need a person
// (worker_blocked, budget, may_have_run, provider_refused, a fallback yes,
// an approval) are never auto-retried or expired by this policy.
const (
	// StaleRetryAfterS: a transient block this old is retried by itself.
	StaleRetryAfterS = 30 * 60
	// MaxStaleRetries bounds those retries; a provider that is still down
	// after them is not hammered forever.
	MaxStaleRetries = 3
	// StaleExpireExhaustedS: once the retries are used up, a task still
	// blocked this long after its last block expires (fails) with the
	// reason on record.
	StaleExpireExhaustedS = 24 * 60 * 60
	// StaleExpireAfterS: a transient block this old expires outright,
	// retries or not; the work it describes is no longer current.
	StaleExpireAfterS = 7 * 24 * 60 * 60
)

// TransientBlock reports whether a blocked reason is the infrastructure
// failing, so retrying later can succeed without anyone deciding anything.
func TransientBlock(reason string) bool {
	switch reason {
	case ReasonModel, ReasonHand, ReasonCutOff:
		return true
	}
	return false
}

// StaleBlocked is the policy for one blocked task blocked ageSeconds ago:
// ResolveRetry to pick it up again by itself, ResolveFail to expire it, or
// "" to leave it. The caller (the daemon's ticker) emits the resolution with
// why as its note, so the retry or expiry is on the record and visible in
// the timeline rather than silent.
func StaleBlocked(t Task, ageSeconds int64) (action, why string) {
	if t.State != StateBlocked || !TransientBlock(t.Reason) || ageSeconds < 0 {
		return "", ""
	}
	switch {
	case ageSeconds >= StaleExpireAfterS:
		return ResolveFail, fmt.Sprintf("expired: blocked %s for %s with no retry succeeding; the work is no longer current", t.Reason, AgeWords(ageSeconds))
	case t.StaleRetries >= MaxStaleRetries && ageSeconds >= StaleExpireExhaustedS:
		return ResolveFail, fmt.Sprintf("expired: blocked %s again after %d automatic retries; a person can start it again if it still matters", t.Reason, t.StaleRetries)
	case t.StaleRetries < MaxStaleRetries && ageSeconds >= StaleRetryAfterS:
		return ResolveRetry, fmt.Sprintf("automatic retry %d of %d: blocked %s for %s, and that cause passes by itself", t.StaleRetries+1, MaxStaleRetries, t.Reason, AgeWords(ageSeconds))
	}
	return "", ""
}

// StaleNote is the visible state of a transiently blocked task: how long it
// has waited and what happens next, for the board and the timeline. Empty
// for blocks that wait on a person, whose Detail already says so.
func StaleNote(t Task, ageSeconds int64) string {
	if t.State != StateBlocked || !TransientBlock(t.Reason) {
		return ""
	}
	switch action, _ := StaleBlocked(t, ageSeconds); action {
	case ResolveRetry:
		return fmt.Sprintf("blocked %s for %s; retrying by itself now", t.Reason, AgeWords(ageSeconds))
	case ResolveFail:
		return fmt.Sprintf("blocked %s for %s; expiring now", t.Reason, AgeWords(ageSeconds))
	}
	if t.StaleRetries >= MaxStaleRetries {
		return fmt.Sprintf("blocked %s for %s; %d automatic retries used up, expires after %s blocked",
			t.Reason, AgeWords(ageSeconds), t.StaleRetries, AgeWords(StaleExpireExhaustedS))
	}
	return fmt.Sprintf("blocked %s for %s; retries by itself after %s blocked (retry %d of %d)",
		t.Reason, AgeWords(ageSeconds), AgeWords(StaleRetryAfterS), t.StaleRetries+1, MaxStaleRetries)
}

// AgeWords says a duration in seconds the way a person would.
func AgeWords(seconds int64) string {
	switch {
	case seconds < 90:
		return fmt.Sprintf("%ds", seconds)
	case seconds < 90*60:
		return fmt.Sprintf("%dm", seconds/60)
	case seconds < 36*60*60:
		return fmt.Sprintf("%dh", seconds/3600)
	}
	return fmt.Sprintf("%dd", seconds/86400)
}
