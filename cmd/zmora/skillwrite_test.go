package main

import (
	"strings"
	"testing"

	"zmora/internal/core"
	"zmora/internal/fake"
)

// The agent keeps a skill from work it did, and a later task is given it by
// name: versioned, evidenced, in use at once under the owner's trusted
// scope, and updated in place instead of duplicated.
func TestSkillWriteKeepsAndReuses(t *testing.T) {
	r := newRig(t)
	r.startDaemon()
	r.waitUp()

	write := func(body string) fake.Script {
		return fake.Script{Turns: []fake.Turn{
			use("skill_list", map[string]string{}),
			use("skill_write", map[string]string{
				"name": "count-things", "description": "Counts things in a file the same way every time.",
				"body": body, "why": "counting kept being worked out from scratch",
				"needs": "read,work", "evidence": "command"}),
			withEvidence(`{"command":"wc -l x: 3"}`),
		}}
	}
	x := r.settled(r.must(brief(write("Use wc -l, never guess. Put the command in evidence as command."))))
	out := outputs(x)
	if x.State != core.StateDone || len(out) != 2 {
		t.Fatalf("%s %s %q", x.State, x.Detail, out)
	}
	if !strings.Contains(out[0], "no skills are kept") || !strings.Contains(out[1], "count-things@1.0.0 is kept and in use now") {
		t.Fatalf("%q", out)
	}

	// Second run: named in the brief, pinned exactly, one step to done.
	sp := brief(fake.Script{Turns: []fake.Turn{withEvidence(`{"command":"wc -l y: 5"}`)}})
	sp.Skills = []string{"count-things"}
	y := r.settled(r.must(sp))
	if y.State != core.StateDone || len(y.Spec.SkillPins) != 1 || y.Spec.SkillPins[0].Version != "1.0.0" {
		t.Fatalf("%s %s pins %+v", y.State, y.Detail, y.Spec.SkillPins)
	}
	if len(y.Steps) >= len(x.Steps) {
		t.Fatalf("reuse took %d steps, first run %d", len(y.Steps), len(x.Steps))
	}

	// The catalogue shows it with its tally, and an update bumps the version.
	z := r.settled(r.must(brief(write("Use wc -l on the named file only. Put the command in evidence as command."))))
	out = outputs(z)
	if !strings.Contains(out[0], "count-things") || !strings.Contains(out[0], "1/1 passed") {
		t.Fatalf("catalogue: %q", out)
	}
	if !strings.Contains(out[1], "count-things@1.1.0 is kept and in use now") {
		t.Fatalf("update: %q", out)
	}
	// Same body again changes nothing.
	w := r.settled(r.must(brief(write("Use wc -l on the named file only. Put the command in evidence as command."))))
	if out = outputs(w); !strings.Contains(out[1], "already says exactly this") {
		t.Fatalf("idempotent: %q", out)
	}
	r.checkReplay()
}
