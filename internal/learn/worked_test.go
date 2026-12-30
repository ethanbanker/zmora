package learn

import (
	"strings"
	"testing"

	"zmora/internal/core"
)

// A skill drafted from work that succeeded: evidence is a completed task (or
// the drafting task itself), adoption without a trial is a person's recorded
// decision, and successes never count as trouble.
func TestWorkedEvidenceAndUntriedAdoption(t *testing.T) {
	h := newHost(t)
	done := h.task("p1", "", true)
	// Evidence that did not happen is refused, and the refusal is recorded.
	bad := Draft{Target: TargetSkill, Text: text("1.0.0", "draft", agent, "Way."),
		Author: agent, Why: "it worked", Class: Worked, Tasks: []string{"t_nope"}}
	evs, err := h.st.Propose(on, "p1", bad)
	if err == nil || len(evs) != 1 || evs[0].Type != EvRefused {
		t.Fatalf("invented evidence: %v %v", evs, err)
	}
	h.put(evs[0])

	d := bad
	d.Tasks = []string{done, "t_9"} // a completed task, and the drafting task
	p := h.propose(d)
	if p.Status != StatusDraft || p.From != "" {
		t.Fatalf("%+v", p)
	}
	// Not in use until adopted; an agent cannot adopt it.
	if _, ok := h.st.Skills().Current("p1", "fix"); ok {
		t.Fatal("a draft is in use")
	}
	if _, err := h.st.AdoptUntried("p1", p.ID, p.Hash, agent, ""); err == nil {
		t.Fatal("an agent adopted its own draft")
	}
	h.must(h.st.AdoptUntried("p1", p.ID, p.Hash, "kim", "saw the diff"))
	if cur, ok := h.st.Skills().Current("p1", "fix"); !ok || cur.Version != "1.0.0" {
		t.Fatalf("current: %+v %v", cur, ok)
	}
	if got := h.proposal(); got.Status != StatusApproved || got.DecidedBy != "kim" {
		t.Fatalf("%+v", got)
	}
	// Successes are not trouble.
	if got := h.st.Unexplained("p1", "", 1); len(got) != 0 {
		t.Fatalf("worked counted as trouble: %+v", got)
	}
	// Replay from the log alone reaches the same place.
	again := NewState()
	for _, ev := range h.log {
		if err := again.Apply(ev); err != nil {
			t.Fatal(err)
		}
	}
	if cur, _ := again.Skills().Current("p1", "fix"); cur.Version != "1.0.0" {
		t.Fatalf("replay current: %+v", cur)
	}
	// Rollback of a first skill retires it.
	h.must(h.st.Rollback("p1", p.ID, "kim", "not after all"))
	if _, ok := h.st.Skills().Current("p1", "fix"); ok {
		t.Fatal("rolled back but still in use")
	}
	_ = core.EvTaskCompleted
	if !strings.Contains(Worked, "worked") {
		t.Fatal(Worked)
	}
}
