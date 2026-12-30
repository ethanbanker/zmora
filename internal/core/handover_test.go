package core

import (
	"fmt"
	"strings"
	"testing"
)

// steps lets a task run n commands, writing so many tokens for each.
func steps(t *testing.T, x Task, n, tokens int) Task {
	t.Helper()
	for range n {
		i := len(x.Steps) + 1
		id := fmt.Sprintf("c%d", i)
		x = must(t, x, ev(EvModelRequested, ModelRequested{Step: i, Attempt: 1, Tier: x.Tier}),
			ev(EvModelResponded, ModelResponded{Step: i, Attempt: 1, Action: Action{Kind: ActTool, Tool: "shell", Input: raw(`{"command":"echo ` + id + `"}`)}, Usage: Usage{TokensOut: tokens}}),
			ev(EvToolRequested, ToolRequested{Step: i, CallID: id, Tool: "shell", Class: ClassWork, Input: raw(`{"command":"echo ` + id + `"}`)}),
			ev(EvToolStarted, ToolStarted{CallID: id}), ev(EvToolFinished, ToolFinished{CallID: id, Output: id}))
	}
	return x
}

func TestASmallTierHandsOver(t *testing.T) {
	start := func(tier string, small *HandOver, change func(*Spec)) Task {
		sp := brief()
		if change != nil {
			change(&sp)
		}
		return must(t, Task{}, ev(EvTaskCreated, sp), ev(EvTaskDispatched, Dispatched{Tier: tier, Reason: "test", Small: small}))
	}
	most := &HandOver{Steps: 5, Tokens: 1000}
	for name, c := range map[string]struct {
		x    Task
		over string
	}{
		"steps":            {steps(t, start(TierHelpers, most, nil), 5, 10), "5 steps"},
		"one less":         {steps(t, start(TierHelpers, most, nil), 4, 10), ""},
		"tokens":           {steps(t, start(TierHelpers, most, nil), 2, 600), "1200 tokens"},
		"light":            {steps(t, start(TierSmall, most, nil), 5, 10), "5 steps"},
		"worker":           {steps(t, start(TierOrchestrator, most, nil), 9, 600), ""},
		"nobody above it":  {steps(t, start(TierHelpers, nil, nil), 30, 600), ""},
		"asked for itself": {steps(t, start(TierHelpers, most, func(s *Spec) { s.Tier = TierHelpers }), 5, 10), "5 steps"},
	} {
		e, _ := Next(c.x).(Emit)
		b, _ := e.Payload.(Blocked)
		if (b.Reason == ReasonOutgrown) != (c.over != "") || !strings.HasPrefix(b.Detail, c.over) {
			t.Errorf("%s: %+v", name, Next(c.x))
		}
	}

	// It goes up once, starts afresh there and is not counted any more.
	x := steps(t, start(TierHelpers, most, nil), 5, 10)
	x = must(t, x, ev(EvTaskBlocked, Next(x).(Emit).Payload))
	if Settled(x) || !Active(x) {
		t.Error("it waits for a person")
	}
	x = must(t, x, ev(EvTaskEscalated, Next(x).(Emit).Payload))
	if x = steps(t, x, 12, 600); x.Tier != TierOrchestrator || x.Escalations != 1 || !strings.Contains(x.Prior[0], "5 steps") {
		t.Errorf("%s %d %q", x.Tier, x.Escalations, x.Prior)
	} else if _, ok := Next(x).(CallModel); !ok {
		t.Errorf("%+v", Next(x))
	}
}
