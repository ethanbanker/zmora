package daemon

import (
	"fmt"
	"testing"
	"time"
)

func TestALimiterForgetsRatherThanFillTheMemory(t *testing.T) {
	var l limiter
	for i := range 3 * limiterMost {
		if !l.take(fmt.Sprint(i), 2, time.Hour) {
			t.Fatal("a new visitor was refused")
		}
		if len(l.seen) > limiterMost {
			t.Fatalf("%d addresses are kept", len(l.seen))
		}
	}
	// What is old goes first.
	l = limiter{seen: map[string][]time.Time{}}
	for i := range limiterMost {
		at := time.Now().Add(-2 * time.Hour)
		if i%2 == 0 {
			at = time.Now()
		}
		l.seen[fmt.Sprint(i)] = []time.Time{at}
	}
	l.take("new", 2, time.Hour)
	if len(l.seen) != limiterMost/2+1 {
		t.Fatalf("%d are left", len(l.seen))
	}
}
