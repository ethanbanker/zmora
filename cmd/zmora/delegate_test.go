package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"zmora/internal/core"
	"zmora/internal/fake"
	"zmora/internal/store"
)

func up(t *testing.T) *rig {
	r := newRig(t)
	r.startDaemon()
	r.waitUp()
	return r
}

func (r *rig) settled(id string) core.Task {
	r.t.Helper()
	r.until(20*time.Second, "task to settle", func() bool { x := r.task(id); return x.ID != "" && core.Settled(x) })
	return r.task(id)
}

func (r *rig) count(task, typ string) (n int) {
	r.t.Helper()
	var evs []core.Event
	if err := call(r.data, "GET", "/events?task="+task, nil, &evs); err != nil {
		r.t.Fatal(err)
	}
	for _, ev := range evs {
		if ev.Type == typ {
			n++
		}
	}
	return n
}

func delegateTo(kids ...core.Spec) fake.Turn {
	b, _ := json.Marshal(map[string]any{"tasks": kids})
	return fake.Turn{Action: core.Action{Kind: core.ActTool, Tool: "delegate", Input: b}}
}

func parent(turns ...fake.Turn) core.Spec {
	sp := brief(fake.Script{Turns: turns})
	sp.Tier = core.TierOrchestrator
	sp.SetLead(true)
	return sp
}

func (r *rig) must(sp core.Spec) string {
	r.t.Helper()
	id, err := r.submit(sp)
	if err != nil {
		r.t.Fatal(err)
	}
	return id
}

func writes(path string, sleep string) core.Spec {
	sp := brief(fake.Script{Turns: []fake.Turn{{Action: shell("mkdir -p out; echo x >> " + path + "; sleep " + sleep)}, finish(path)}})
	sp.Output = path
	return sp
}

func TestB1BadBriefNeverReachesAModel(t *testing.T) {
	r := up(t)
	sp := brief(fake.Script{Turns: []fake.Turn{finish()}})
	sp.Verification = ""
	if _, err := r.submit(sp); err == nil || !strings.Contains(err.Error(), "verification: missing") {
		t.Fatalf("got %v", err)
	}
	if r.count("", core.EvBriefRefused) != 1 || r.count("", core.EvModelRequested) != 0 || r.count("", core.EvTaskCreated) != 0 {
		t.Fatal("refusal not logged, or something ran")
	}
	// The same from a model: its brief is refused, bounded, and no child exists.
	x := r.settled(r.must(parent(delegateTo(sp))))
	if x.Reason != core.ReasonRefusals || r.count("", core.EvTaskCreated) != 1 {
		t.Fatalf("%s: %s", x.Reason, x.Detail)
	}
}

func TestB2OneWriterPerOutput(t *testing.T) {
	r := up(t)
	x := r.settled(r.must(parent(delegateTo(writes("out/a", "0.3"), writes("out/a", "0"), writes("out/b", "0")), finish())))
	got := x.Steps[0].Returned
	if x.State != core.StateDone || got[0].State != core.StateDone || got[2].State != core.StateDone {
		t.Fatalf("%s %+v", x.State, got)
	}
	if got[1].State != "refused" || !strings.Contains(got[1].Reason, "out/a is being written by") {
		t.Fatalf("%+v", got[1])
	}
	// Across unrelated tasks, and freed once the writer is done.
	first := r.must(writes("out/c", "0.5"))
	if _, err := r.submit(writes("out", "0")); err == nil || !strings.Contains(err.Error(), first) {
		t.Fatalf("got %v", err)
	}
	r.settled(first)
	r.must(writes("out/c", "0"))
}

func TestB3DepthAndFanOut(t *testing.T) {
	r := up(t)
	leaf := brief(fake.Script{Turns: []fake.Turn{finish()}})
	level2 := brief(fake.Script{Turns: []fake.Turn{delegateTo(leaf), finish()}})
	level1 := brief(fake.Script{Turns: []fake.Turn{delegateTo(level2), finish()}})
	x := r.settled(r.must(parent(delegateTo(level1), finish())))
	if x.State != core.StateDone {
		t.Fatal(x.State, x.Detail)
	}
	mid := r.task(x.Steps[0].Children[0].ID)
	low := r.task(mid.Steps[0].Children[0].ID)
	if len(low.Steps) != 2 || !strings.Contains(strings.Join(low.Steps[0].Refused, ""), "level 3, the limit is 2") {
		t.Fatalf("%+v", low.Steps)
	}

	var nine []core.Spec
	for range 9 {
		nine = append(nine, leaf)
	}
	x = r.settled(r.must(parent(delegateTo(nine...), finish())))
	for i, c := range x.Steps[0].Returned {
		if (c.State == "refused") != (i == 8) {
			t.Fatalf("child %d: %+v", i+1, c)
		}
	}
	if !strings.Contains(x.Steps[0].Returned[8].Reason, "8 are already running") {
		t.Fatal(x.Steps[0].Returned[8].Reason)
	}
}

func TestB4BudgetStopsTheChild(t *testing.T) {
	r := up(t)
	// The second answer gets room for the 5000 tokens that are left, not 6000.
	endless := brief(fake.Script{Turns: []fake.Turn{{Tokens: 6000, Action: shell("echo working")}}})
	endless.Budget.MaxTokens = 11000
	slow := brief(fake.Script{Turns: []fake.Turn{{Action: shell("sleep 60")}}})
	slow.Budget.MaxWallSeconds = 1
	t0 := time.Now()
	x := r.settled(r.must(parent(delegateTo(endless, slow), finish())))
	for _, c := range x.Steps[0].Returned {
		k := r.task(c.ID)
		if c.State != core.StateBlocked || k.Reason != core.ReasonBudget || len(k.Partial) == 0 || c.CostUSD == 0 {
			t.Fatalf("%+v partial %q", c, k.Partial)
		}
	}
	if k := r.task(x.Steps[0].Children[0].ID); k.Usage.TokensOut != 11000 {
		t.Fatalf("stopped at %d tokens of 11000", k.Usage.TokensOut)
	}
	// With less left than an answer needs, no call is made.
	few := brief(fake.Script{Turns: []fake.Turn{{Tokens: 8000, Action: shell("echo working")}}})
	few.Budget.MaxTokens = 12000
	k := r.settled(r.must(few))
	if k.State != core.StateBlocked || k.Reason != core.ReasonBudget || k.Usage.TokensOut != 8000 || !strings.Contains(k.Detail, "4000 are left") {
		t.Fatalf("%s %s %s after %d tokens", k.State, k.Reason, k.Detail, k.Usage.TokensOut)
	}
	if d := time.Since(t0); d > 10*time.Second {
		t.Fatalf("the slow command was not stopped: %s", d)
	}
}

func TestB5B6EscalationIsBoundedAndNeverBackToLocal(t *testing.T) {
	r := up(t)
	noEvidence := fake.Turn{Action: core.Action{Kind: core.ActComplete, Summary: "done"}}
	sp := brief(fake.Script{Tiers: map[string][]fake.Turn{core.TierHelpers: {noEvidence}, core.TierOrchestrator: {finish()}}})
	sp.Tier, sp.Verification = core.TierAuto, "$ true"
	id := r.must(sp)
	x := r.settled(id)
	if x.State != core.StateDone || x.Tier != core.TierOrchestrator || len(x.Steps) != core.MaxRefusals+1 {
		t.Fatalf("%s at %s after %d steps", x.State, x.Tier, len(x.Steps))
	}

	sp = brief(fake.Script{Tiers: map[string][]fake.Turn{
		core.TierHelpers:      {{Action: shell("mkdir -p out; echo no > out/r")}, finish("out/r")},
		core.TierOrchestrator: {{Action: shell("mkdir -p out; echo ok > out/r")}, finish("out/r")}}})
	sp.Tier, sp.Verification, sp.Output = core.TierAuto, "$ grep -q ok out/r", "out/r"
	id = r.must(sp)
	x = r.settled(id)
	if x.State != core.StateDone || r.count(id, core.EvTaskEscalated) != 1 || r.count(id, core.EvAttemptFailed) != 2 {
		t.Fatalf("%s %s", x.State, x.Detail)
	}
	r.checkReplay()
	st, err := store.Open(r.data + "/zmora.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	evs, _ := st.Events(id, 0, 0)
	var tiers []string
	for _, ev := range evs {
		var p core.ModelRequested
		if ev.Type == core.EvModelRequested {
			json.Unmarshal(ev.Payload, &p)
			tiers = append(tiers, p.Tier)
		}
	}
	if got := strings.Join(tiers, " "); got != "local local local worker worker" {
		t.Fatal(got)
	}
}

func TestD1CompletionGate(t *testing.T) {
	r := up(t)
	ev := json.RawMessage(`{"ran":"x"}`)
	done := func(a core.Action) fake.Turn { a.Kind = core.ActComplete; return fake.Turn{Action: a} }
	make := fake.Turn{Action: shell("mkdir -p out; echo x > out/d")}
	sp := brief(fake.Script{Turns: []fake.Turn{
		done(core.Action{Summary: "s", Artifacts: []string{"out/d"}}), // no evidence
		done(core.Action{Summary: "s", Evidence: ev}),                 // declared output missing
		make, //
		done(core.Action{Summary: "s", Evidence: ev, Artifacts: []string{"out/d"}}), // accepted
	}})
	sp.Output = "out/d"
	x := r.settled(r.must(sp))
	if x.State != core.StateDone || x.Refusals != 2 || len(x.Steps) != 4 {
		t.Fatalf("%s: %d refusals in %d steps", x.State, x.Refusals, len(x.Steps))
	}
	sp = brief(fake.Script{Turns: []fake.Turn{done(core.Action{Summary: "s", Evidence: ev, Artifacts: []string{"/no/such"}})}})
	if x = r.settled(r.must(sp)); x.State != core.StateBlocked || !strings.Contains(x.Detail, "/no/such") {
		t.Fatalf("%s %s", x.State, x.Detail)
	}
}

func TestE4CostsAddUp(t *testing.T) {
	r := up(t)
	local := brief(fake.Script{Turns: []fake.Turn{finish()}})
	local.Tier = core.TierHelpers
	deep := local
	deep.Tier = core.TierDeep
	x := r.settled(r.must(parent(delegateTo(local, deep), finish())))
	var rows []store.CostRow
	if err := call(r.data, "GET", "/costs", nil, &rows); err != nil {
		t.Fatal(err)
	}
	var viaRows, viaTasks float64
	tiers := map[string]int{}
	for _, c := range rows {
		viaRows += c.CostUSD
		tiers[c.Tier] += c.Calls
	}
	var all []core.Task
	call(r.data, "GET", "/tasks", nil, &all)
	for _, k := range all {
		viaTasks += k.Usage.CostUSD
	}
	near := func(a, b float64) bool { return a-b < 1e-9 && b-a < 1e-9 }
	if !near(viaRows, 0.004) || !near(viaTasks, 0.004) || !near(x.Usage.CostUSD+x.ChildCost, 0.004) {
		t.Fatalf("rows %v, tasks %v, tree %v", viaRows, viaTasks, x.Usage.CostUSD+x.ChildCost)
	}
	if fmt.Sprint(tiers) != "map[deep:1 local:1 orchestrator:2]" {
		t.Fatal(tiers)
	}
}

func TestAChildCannotGetMoreThanItsParentHas(t *testing.T) {
	r := up(t)
	kid := brief(fake.Script{Turns: []fake.Turn{finish()}})
	kid.Scope = []string{"/etc"}
	kid.Capabilities = []string{"read", "external-write"}
	p := parent(delegateTo(kid), finish())
	p.Scope = []string{"proj"}
	x := r.settled(r.must(p))
	got := strings.Join(x.Steps[0].Refused, "")
	if !strings.Contains(got, "/etc is outside your own scope") || !strings.Contains(got, "do not hold external-write") {
		t.Fatal(got)
	}
}

// Kill the daemon after every persisted event of a delegation.
func TestDelegationSurvivesEveryKill(t *testing.T) {
	r := newRig(t)
	kid := func(n int) core.Spec {
		sp := brief(fake.Script{Turns: []fake.Turn{{Action: shell(fmt.Sprintf("echo step%d >> ran; echo x > out%d", n, n))}, finish("ran")}})
		sp.Output = fmt.Sprintf("out%d", n)
		return sp
	}
	kills := 0
	for n := 3; ; n++ {
		os.Remove(r.work + "/ran")
		r.startDaemon()
		r.waitUp()
		p := parent(fake.Turn{SleepMS: 60, Action: delegateTo(kid(1), kid(2)).Action}, finish())
		id := r.must(p)
		kill9(r.daemon)
		r.startDaemon(fmt.Sprintf("ZMORA_TEST_KILL_AFTER_COMMITS=%d", n))
		killed := false
		for !killed && r.task(id).State != core.StateDone {
			select {
			case <-r.daemon.died:
				killed = true
			case <-time.After(20 * time.Millisecond):
			}
		}
		if killed {
			kills++
			r.startDaemon()
			r.waitUp()
		}
		if x := r.settled(id); x.State != core.StateDone {
			t.Fatalf("kill %d: %s %s", n, x.State, x.Detail)
		}
		if got := r.lines(); got["step1"] != 1 || got["step2"] != 1 {
			t.Fatalf("kill %d: ran %v", n, got)
		}
		kids := 0
		var all []core.Task
		call(r.data, "GET", "/tasks", nil, &all)
		for _, k := range all {
			if k.Spec.ParentID == id {
				kids++
			}
		}
		if kids != 2 {
			t.Fatalf("kill %d: %d children", n, kids)
		}
		r.checkReplay()
		if !killed {
			break
		}
	}
	t.Logf("%d crash points", kills)
	if kills < 15 {
		t.Fatalf("only %d crash points", kills)
	}
}

// A brief that failed does not get another try at the same tier by being handed out
// again, not even with an easier check. At the top it is refused.
func TestTheSameBriefDoesNotStartOver(t *testing.T) {
	r := up(t)
	no := []fake.Turn{{Action: core.Action{Kind: core.ActBlocked, Reason: "cannot tell"}}}
	kid := brief(fake.Script{Tiers: map[string][]fake.Turn{core.TierHelpers: no, core.TierOrchestrator: no, core.TierDeep: no}})
	kid.Tier, kid.Verification = core.TierHelpers, "$ test -d ."
	easier := kid
	easier.Verification = "$ true"
	other := kid
	other.Goal = "another thing"
	x := r.settled(r.must(parent(delegateTo(kid), delegateTo(easier), delegateTo(easier), delegateTo(other), finish())))
	if x.State != core.StateDone {
		t.Fatal(x.State, x.Detail)
	}
	var kids []core.Task
	refused := 0
	for _, s := range x.Steps {
		for _, c := range s.Children {
			if c.ID != "" {
				kids = append(kids, r.task(c.ID))
			}
		}
	}
	refused = r.count(x.ID, core.EvGateRefused)
	if len(kids) != 3 || refused != 1 {
		t.Fatalf("%d helpers, %d refused", len(kids), refused)
	}
	for i, want := range []struct{ failed, starts, ends string }{{"", core.TierHelpers, core.TierOrchestrator}, {core.TierOrchestrator, core.TierDeep, core.TierDeep}, {"", core.TierHelpers, core.TierOrchestrator}} {
		starts, _ := core.Route(kids[i].Spec)
		if k := kids[i]; k.Spec.Failed != want.failed || starts != want.starts || k.Tier != want.ends {
			t.Errorf("helper %d: failed before at %q, starts at %s, ended at %s", i, k.Spec.Failed, starts, k.Tier)
		}
	}
	r.checkReplay()
}
