package core

import (
	"strings"
	"testing"
)

// The capability gate, measured Dec 30, 2026: format/tool/non-counting
// extraction at parity on a 9B, reasoning/counting/long-context not.
func TestSmallSuitable(t *testing.T) {
	base := func() Spec {
		return Spec{Goal: "pull the fields", Brief: "from the attached record",
			Playbook: "extraction", Output: ReadOnly, Capabilities: []string{"read"}}
	}
	cases := []struct {
		name string
		tier string
		mut  func(*Spec)
		want bool
	}{
		{"extraction local", TierLocal, nil, true},
		{"classification light", TierLight, func(s *Spec) { s.Playbook = "classification" }, true},
		{"format local", TierLocal, func(s *Spec) { s.Playbook = "format" }, true},
		{"test-run read-only", TierLocal, func(s *Spec) { s.Playbook = "test-run" }, true},
		{"test-run writing", TierLocal, func(s *Spec) { s.Playbook, s.Output = "test-run", "out" }, false},
		{"swarm-slice writing", TierLocal, func(s *Spec) { s.Playbook, s.Output = "swarm-slice", "out" }, false},
		{"verified read-only, no playbook", TierLocal, func(s *Spec) {
			s.Playbook, s.Verification = "none", "$ test -s out.txt"
		}, true},
		{"review", TierLocal, func(s *Spec) { s.Playbook = "review" }, false},
		{"no playbook", TierLocal, func(s *Spec) { s.Playbook = "none" }, false},
		{"uncertain", TierLocal, func(s *Spec) { s.Uncertain = true }, false},
		{"needs send", TierLocal, func(s *Spec) {
			s.Capabilities = append(s.Capabilities, ClassExternalWrite)
			s.NeedsSend = true
		}, false},
		{"inherited external-write, no send", TierLocal, func(s *Spec) {
			s.Capabilities = append(s.Capabilities, ClassExternalWrite)
			s.CapsInherited = true
		}, true},
		{"counting rows", TierLocal, func(s *Spec) {
			s.Brief = "count errors per service\n" + strings.Repeat("log line\n", 30)
		}, false},
		{"counting few lines", TierLocal, func(s *Spec) {
			s.Brief = "count the fields\nname\nport"
		}, true},
		{"aggregating rows", TierLocal, func(s *Spec) {
			s.Brief = "sum the weights\n" + strings.Repeat("row\n", 30)
		}, false},
		{"money math", TierLocal, func(s *Spec) {
			s.Playbook, s.Brief = "none", "calculate the total with 8% tax and 15% discount"
		}, false},
		{"long brief", TierLocal, func(s *Spec) {
			s.Playbook, s.Brief = "summary", strings.Repeat("word ", 8000)
		}, false},
		{"worker never", TierWorker, nil, false},
		{"deep never", TierDeep, nil, false},
		{"orchestrator never", TierOrchestrator, nil, false},
	}
	for _, c := range cases {
		sp := base()
		if c.mut != nil {
			c.mut(&sp)
		}
		if ok, why := SmallSuitable(sp, c.tier); ok != c.want {
			t.Errorf("%s: SmallSuitable = %v (%q), want %v", c.name, ok, why, c.want)
		}
	}
}
