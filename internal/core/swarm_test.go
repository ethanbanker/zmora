package core

import (
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Fix 7, measured Dec 29: execution concurrency 4 under a delegation cap of
// 8, and N=12 helpers refused mid-call, forcing an extra orchestrator round.
// The default is 8, a configured value is respected, and a batch beyond the
// cap queues instead of refusing.
func TestExecutionConcurrencyDefaultAndConfig(t *testing.T) {
	if got := ExecutionConcurrency(0); got != 8 {
		t.Fatalf("default concurrency %d, want 8 (was effectively 4)", got)
	}
	if got := ExecutionConcurrency(4); got != 4 {
		t.Fatalf("configured 4 not respected: %d", got)
	}
	if got := ExecutionConcurrency(12); got != 12 {
		t.Fatalf("configured 12 not respected: %d", got)
	}
	if got := ExecutionConcurrency(500); got != MaxExecutionConcurrency {
		t.Fatalf("absurd config not clamped: %d", got)
	}
}

func TestDelegationQueuesBeyondCap(t *testing.T) {
	d := PlanDelegation(0, 0, 12)
	if d.Admit != 8 || d.Queue != 4 || d.Refuse != 0 {
		t.Fatalf("12 helpers at default: %+v, want 8 admitted, 4 queued, 0 refused", d)
	}
	if !strings.Contains(d.Note, "queued") || !strings.Contains(d.Note, "none were refused") {
		t.Fatalf("note does not say what happened: %q", d.Note)
	}
	if waves := Waves(12, 0); len(waves) != 2 || waves[0] != 8 || waves[1] != 4 {
		t.Fatalf("waves %v, want [8 4]", waves)
	}
	// Already busy: the rest queues, still no refusal.
	d = PlanDelegation(6, 0, 12)
	if d.Admit != 2 || d.Queue != 10 || d.Refuse != 0 {
		t.Fatalf("12 helpers with 6 live: %+v", d)
	}
	// Only past MaxLiveChildren is anything refused, and only the excess.
	d = PlanDelegation(0, 0, MaxLiveChildren+5)
	if d.Refuse != 5 || d.Admit+d.Queue != MaxLiveChildren {
		t.Fatalf("oversized batch: %+v", d)
	}
	if !strings.Contains(d.Note, "not admitted") {
		t.Fatalf("excess refusal not explained: %q", d.Note)
	}
	// A configured concurrency of 4 is respected by the plan too.
	if d = PlanDelegation(0, 4, 12); d.Admit != 4 || d.Queue != 8 || d.Refuse != 0 {
		t.Fatalf("configured 4: %+v", d)
	}
}

// Unit-level spawn proof: 12 helpers through a semaphore sized by the
// default concurrency run 8 at once, the other 4 queue (not refused), and
// all 12 finish in two waves.
func TestSpawnWavesRunEightConcurrentTwelveQueued(t *testing.T) {
	conc := ExecutionConcurrency(0)
	plan := PlanDelegation(0, 0, 12)
	if plan.Refuse != 0 {
		t.Fatalf("batch refused: %+v", plan)
	}
	sem := make(chan struct{}, conc)
	release := make(chan struct{})
	var running, peak, done atomic.Int32
	started := make(chan struct{}, 12)
	var wg sync.WaitGroup
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{} // queue here beyond the cap; never refused
			n := running.Add(1)
			for {
				p := peak.Load()
				if n <= p || peak.CompareAndSwap(p, n) {
					break
				}
			}
			started <- struct{}{}
			<-release
			running.Add(-1)
			<-sem
			done.Add(1)
		}()
	}
	// First wave: exactly 8 start, the 9th does not.
	for range conc {
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("first wave did not fill")
		}
	}
	select {
	case <-started:
		t.Fatal("a 9th helper started beyond the concurrency cap")
	case <-time.After(100 * time.Millisecond):
	}
	if got := running.Load(); got != 8 {
		t.Fatalf("running %d, want 8", got)
	}
	close(release) // both waves drain
	wg.Wait()
	if done.Load() != 12 || peak.Load() != 8 {
		t.Fatalf("done %d peak %d, want 12 done, peak 8", done.Load(), peak.Load())
	}
}
