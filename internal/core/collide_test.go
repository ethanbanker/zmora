package core

import "testing"

func TestWhoKeepsWhomOut(t *testing.T) {
	task := func(output string, own bool) Spec { return Spec{Output: output, OwnCopy: own, Tier: TierOrchestrator} }
	lead := Spec{Output: ".", Tier: TierOrchestrator}
	lead.SetLead(true)
	for _, c := range []struct {
		name string
		a, b Spec
		want bool
	}{
		{"the same file", task("a", false), task("a", false), true},
		{"a file in the folder", task("out/a", false), task("out", false), true},
		{"two copies", task(".", true), task(".", true), false},
		{"a conversation and one file", task(".", true), task("a", false), false},
		{"a copy of one file, and all of it", task("a", true), task(".", false), true},
		{"the same place, one a copy", task("a", true), task("./a", false), true},
		{"a lead and anybody", lead, task("a", false), false},
	} {
		if Collide(c.a, c.b) != c.want || Collide(c.b, c.a) != c.want {
			t.Errorf("%s: not %v", c.name, c.want)
		}
	}
}
