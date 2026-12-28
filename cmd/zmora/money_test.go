package main

import (
	"strings"
	"testing"

	"zmora/internal/core"
	"zmora/internal/fake"
)

// A parent with nothing left has nothing to give. A zero or negative share would
// read as "no limit" further down.
func TestAParentWithoutMoneyCannotDelegate(t *testing.T) {
	r := up(t)
	kid := func() core.Spec { return brief(fake.Script{Turns: []fake.Turn{finish()}}) }
	sp := parent(delegateTo(kid()), finish())
	sp.Budget.MaxCostUSD = 0.0005 // each scripted call costs twice that
	x := r.settled(r.must(sp))
	if n := len(r.kids(x.ID)); n != 0 {
		t.Fatalf("%d helpers were started by a task that had spent twice its budget", n)
	}
	if said := strings.Join(append(x.Steps[0].Refused, x.Detail), " "); !strings.Contains(said, "is used up") {
		t.Fatalf("refused without saying why: %q", said)
	}
	x = r.settled(r.must(parent(delegateTo(kid(), kid()), finish())))
	kids := r.kids(x.ID)
	if len(kids) != 2 || kids[0].Spec.Budget.MaxCostUSD <= 0 || kids[0].Spec.Budget.MaxCostUSD+kids[1].Spec.Budget.MaxCostUSD > x.Spec.Budget.MaxCostUSD {
		t.Fatalf("shares %+v of %v", kids, x.Spec.Budget)
	}
}
