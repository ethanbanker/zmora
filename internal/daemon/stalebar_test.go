package daemon

import (
	"regexp"
	"testing"

	"zmora/internal/core"
)

// A page that has just loaded must not look out of date to itself: the
// words in data-seq are the words /seq answers, card tick included. When
// they differed, every load did a spurious refresh a second later, and any
// drift in that second became a "something changed" bar on a fresh page.
func TestPageSeqIsWhatSeqAnswers(t *testing.T) {
	e := &Engine{}
	e.seq.Store(9531)
	e.cardTick.Store(7)
	if got := e.seqWords(); got != "9531.7" {
		t.Fatalf("seqWords = %q, want 9531.7", got)
	}
	s := uiHTML(t, BoardPage{Shell: Shell{SetUp: true, Seq: e.seqWords()}})
	uiHas(t, s, `data-seq="9531.7"`)
	// The bar can be waved away, and says what it is in plain words.
	uiHas(t, s, `data-wave`, "Not now", "Newer information is ready. Show it")
	uiLacks(t, s, "Something changed")
}

// The same stopped task is the same decision however many steps it has
// taken since: a step count in its name made it count as a brand-new
// decision, and a brand-new bar, every time it moved.
func TestStuckDecisionNameDoesNotChangeWithSteps(t *testing.T) {
	name := regexp.MustCompile(`data-decision="([^"]+)"`)
	seen := map[string]bool{}
	for _, steps := range []int{1, 5, 40} {
		task := core.Task{ID: "t1", State: core.StateBlocked, Reason: core.ReasonModel,
			Spec: core.Spec{Goal: "g"}, Steps: make([]core.Step, steps)}
		s := uiHTML(t, BoardPage{Shell: Shell{SetUp: true}, Decide: []core.Task{task}})
		m := name.FindStringSubmatch(s)
		if m == nil {
			t.Fatalf("steps %d: no decision on the page", steps)
		}
		seen[m[1]] = true
	}
	if len(seen) != 1 {
		t.Fatalf("decision names %v, want one name for one stopped task", seen)
	}
}
