package core

import (
	"strings"
	"testing"
)

// Fix 10, measured Dec 29: 15 blocked pre-fix model_unavailable probes never
// auto-retried or expired. Transient blocks retry by themselves a bounded
// number of times, then expire visibly; blocks needing a person never do.
func TestStaleBlockedPolicy(t *testing.T) {
	blocked := func(reason string, retries int) Task {
		return Task{State: StateBlocked, Reason: reason, StaleRetries: retries}
	}
	cases := []struct {
		task Task
		age  int64
		want string
	}{
		{blocked(ReasonModel, 0), 60, ""},                                 // fresh: wait
		{blocked(ReasonModel, 0), StaleRetryAfterS, ResolveRetry},         // stale: retry itself
		{blocked(ReasonModel, 0), 2 * 24 * 3600, ResolveRetry},            // the Dec 29 probes
		{blocked(ReasonHand, 1), StaleRetryAfterS + 1, ResolveRetry},      //
		{blocked(ReasonCutOff, 2), StaleRetryAfterS + 1, ResolveRetry},    //
		{blocked(ReasonModel, MaxStaleRetries), StaleRetryAfterS + 1, ""}, // retries used up, not yet expired
		{blocked(ReasonModel, MaxStaleRetries), StaleExpireExhaustedS, ResolveFail},
		{blocked(ReasonModel, 0), StaleExpireAfterS, ResolveFail}, // ancient: expire outright
		{blocked(ReasonWorker, 0), StaleExpireAfterS * 2, ""},     // needs a person
		{blocked(ReasonBudget, 0), StaleExpireAfterS * 2, ""},     //
		{blocked(ReasonMayHaveRun, 0), StaleExpireAfterS * 2, ""}, //
		{blocked(ReasonProvider, 0), StaleExpireAfterS * 2, ""},   //
		{blocked(ReasonFallback, 0), StaleExpireAfterS * 2, ""},   // a yes is a person's
		{blocked(ReasonApproval, 0), StaleExpireAfterS * 2, ""},   //
		{Task{State: StateRunning, Reason: ReasonModel}, StaleExpireAfterS, ""},
	}
	for _, c := range cases {
		action, why := StaleBlocked(c.task, c.age)
		if action != c.want {
			t.Errorf("%s retries=%d age=%ds: action %q, want %q", c.task.Reason, c.task.StaleRetries, c.age, action, c.want)
		}
		if action != "" && why == "" {
			t.Errorf("%s: %s with no visible reason", c.task.Reason, action)
		}
	}
	// Visible state while waiting.
	note := StaleNote(blocked(ReasonModel, 0), 2*24*3600)
	if !strings.Contains(note, "retrying by itself") {
		t.Errorf("stale note: %q", note)
	}
	if note := StaleNote(blocked(ReasonWorker, 999999), 999999); note != "" {
		t.Errorf("person-blocked task got a stale note: %q", note)
	}
}

// Retries out of a transient block are counted in the fold, whoever asked,
// so the bound holds across restarts; then expiry is a legal resolution.
func TestStaleRetriesCountedAndExpiryApplies(t *testing.T) {
	task := started(t)
	for i := 1; i <= MaxStaleRetries; i++ {
		task = must(t, task, ev(EvTaskBlocked, Blocked{Reason: ReasonModel, Detail: "provider down"}))
		if action, _ := StaleBlocked(task, StaleRetryAfterS); action != ResolveRetry {
			t.Fatalf("retry %d: policy said %q", i, action)
		}
		task = must(t, task, ev(EvTaskResolved, Resolved{Decision: ResolveRetry, By: "system", Note: "automatic retry"}))
		if task.StaleRetries != i || task.State != StateRunning {
			t.Fatalf("after retry %d: retries=%d state=%s", i, task.StaleRetries, task.State)
		}
	}
	task = must(t, task, ev(EvTaskBlocked, Blocked{Reason: ReasonModel, Detail: "still down"}))
	action, why := StaleBlocked(task, StaleExpireExhaustedS)
	if action != ResolveFail {
		t.Fatalf("exhausted policy said %q", action)
	}
	task = must(t, task, ev(EvTaskResolved, Resolved{Decision: ResolveFail, By: "system", Note: why}))
	if task.State != StateFailed || !strings.Contains(task.Detail, "expired") {
		t.Fatalf("expiry not visible: %s %q", task.State, task.Detail)
	}
}
