package learn

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"zmora/internal/core"
	"zmora/internal/skill"
)

const agent = "agent:t_9"

var on = Config{Drafting: true}

// host appends and applies, as the daemon will.
type host struct {
	t   *testing.T
	st  *State
	log []core.Event
	n   int
}

func newHost(t *testing.T) *host { return &host{t: t, st: NewState()} }

func (h *host) put(ev core.Event) {
	h.t.Helper()
	if err := h.try(ev); err != nil {
		h.t.Fatal(err)
	}
}

func (h *host) try(ev core.Event) error {
	ev.Seq = int64(len(h.log) + 1)
	ev.TS = time.Date(2030, 1, 1, 0, 0, len(h.log), 0, time.UTC).Format(time.RFC3339)
	if err := h.st.Apply(ev); err != nil {
		return err
	}
	h.log = append(h.log, ev)
	return nil
}

func (h *host) must(ev core.Event, err error) {
	h.t.Helper()
	if err != nil {
		h.t.Fatal(err)
	}
	h.put(ev)
}

func text(ver, status, author, body string, extra ...string) string {
	return "---\nname: fix\nversion: " + ver + "\nkind: skill\ndescription: Fixes.\nstatus: " + status + "\ntier: local\nauthor: \"" + author +
		"\"\neval: untested\nevidence: [command]\n" + strings.Join(append(extra, "---"), "\n") + "\n" + body
}

// task runs one with the given skill version; ok says how it ends.
func (h *host) task(profile, ref string, ok bool, evs ...core.Event) string {
	h.t.Helper()
	h.n++
	id := fmt.Sprintf("t_%d", h.n)
	put := func(typ string, p any) {
		h.t.Helper()
		ev := event(profile, typ, p)
		ev.TaskID = id
		h.put(ev)
	}
	put(core.EvTaskCreated, core.Spec{})
	if ref != "" {
		_, ev, bad := h.st.Skills().Attach(id, skill.Brief{Profile: profile, Spec: core.Spec{Tier: core.TierHelpers}, Evidence: []string{"command"}}, []string{ref})
		if bad != nil {
			h.t.Fatal(bad)
		}
		h.put(ev)
	}
	put(core.EvTaskDispatched, core.Dispatched{Tier: core.TierHelpers})
	for _, ev := range evs {
		ev.Profile, ev.TaskID = profile, id
		h.put(ev)
	}
	if ok {
		put(core.EvTaskCompleted, core.Completed{})
	} else {
		put(core.EvTaskFailed, core.Failed{Reason: "gave up"})
	}
	return id
}

func refused(reasons ...string) core.Event {
	return event("", core.EvGateRefused, core.GateRefused{Reasons: reasons})
}

// ready is a library with fix@1.0.0, some tasks where it went wrong, and a task set.
func ready(t *testing.T, cases int) (*host, []string) {
	h := newHost(t)
	h.must(h.st.Skills().Record("p1", text("1.0.0", "active", "kim", "Old way.")))
	var tasks []string
	for range 3 {
		tasks = append(tasks, h.task("p1", "fix@1.0.0", false, refused("evidence: command is missing")))
	}
	for i := range cases {
		h.must(h.st.AddCase("p1", "basic", testCase(fmt.Sprintf("case-%d", i))))
	}
	return h, tasks
}

func testCase(name string) Case {
	return Case{Name: name, Spec: core.Spec{Goal: name, Brief: "b", Scope: []string{"work"}, Output: "read-only", Verification: "look"}, Expect: "the right thing", By: "kim"}
}

func draft(tasks []string) Draft {
	return Draft{Target: TargetSkill, Text: text("1.1.0", "draft", agent, "New way.", "parent: 1.0.0"), Author: agent, Why: "command goes missing", Class: GateRefused, Tasks: tasks}
}

func (h *host) propose(d Draft) Proposal {
	h.t.Helper()
	evs, err := h.st.Propose(on, "p1", d)
	if err != nil {
		h.t.Fatal(err)
	}
	for _, ev := range evs {
		h.put(ev)
	}
	return h.proposal()
}

func (h *host) proposal() Proposal { return h.st.Proposals("p1")[0] }

// world is a fake runner and judge: a version passes as often as it is told to.
type world struct {
	mu       sync.Mutex
	pass     map[string]float64 // by a word in the skill text
	n        map[string]int
	attempts []Attempt
	asked    []Question
	cost     float64
}

func (w *world) Run(_ context.Context, a Attempt) (Output, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.attempts = append(w.attempts, a)
	for word, rate := range w.pass {
		if strings.Contains(a.Skill, word) {
			w.n[word]++
			good := math.Floor(float64(w.n[word])*rate) > math.Floor(float64(w.n[word]-1)*rate)
			return Output{Text: map[bool]string{true: "right", false: "wrong"}[good], CostUSD: w.cost, Evidence: "run"}, nil
		}
	}
	return Output{Failed: true}, nil
}

func (w *world) Passed(_ context.Context, q Question) (bool, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.asked = append(w.asked, q)
	return q.Text == "right", nil
}

func newWorld(old, new float64) *world {
	return &world{pass: map[string]float64{"Old": old, "New": new}, n: map[string]int{}, cost: 0.01}
}

func (h *host) run(id string, w *world) {
	h.t.Helper()
	tr, err := h.st.Trial("p1", id)
	if err != nil {
		h.t.Fatal(err)
	}
	if err := tr.Run(context.Background(), w, w, 4, h.try); err != nil {
		h.t.Fatal(err)
	}
}

func (h *host) evaluate(old, new float64, runs int, k Kill) (Proposal, Report) {
	h.t.Helper()
	p := h.proposal()
	h.must(h.st.Start("p1", p.ID, "basic", runs, k, "kim"))
	h.run(p.ID, newWorld(old, new))
	r, err := h.st.Report("p1", p.ID)
	if err != nil {
		h.t.Fatal(err)
	}
	return h.proposal(), r
}

func (h *host) version() string {
	e, _ := h.st.Skills().Current("p1", "fix")
	return e.Version
}

func TestSignalsCountWithTasks(t *testing.T) {
	h := newHost(t)
	h.must(h.st.Skills().Record("p1", text("1.0.0", "active", "kim", "x")))
	call := event("", core.EvToolRequested, core.ToolRequested{CallID: "c1", Tool: "mail"})
	deny := event("", core.EvApprovalDecided, core.Decided{CallID: "c1", Decision: core.Deny, By: "kim"})
	edit := event("", core.EvApprovalDecided, core.Decided{CallID: "c1", Decision: core.Approve, By: "kim", Input: json.RawMessage(`{"a":1}`)})
	up := event("", core.EvTaskEscalated, core.Escalated{From: "local", To: "worker", Reason: "two_failures at local"})
	a := h.task("p1", "fix@1.0.0", true, refused(`artifact "a.txt" is missing after 3 tries`), refused(`artifact "a.txt" is missing after 4 tries`))
	b := h.task("p1", "fix@1.0.0", true, refused(`artifact "b.txt" is missing after 12 tries`), up, refused("other"))
	c := h.task("p1", "", false, call, deny, edit, event("", core.EvAttemptFailed, core.AttemptFailed{}),
		event("", core.EvBudgetExceeded, core.Blocked{Detail: "used 500 of 400 tokens"}), event("", core.EvToolFinished, core.ToolFinished{CallID: "c1", Refused: []string{"x"}}))
	h.task("p2", "", true, refused(`artifact "a.txt" is missing after 3 tries`))

	got := h.st.Signals("p1", "", 2)
	if len(got) != 1 || got[0].Count != 3 || !slices.Equal(got[0].Tasks, []string{a, b}) || got[0].Skill != "fix@1.0.0" || got[0].Tier != core.TierHelpers || got[0].Reason != "artifact * is missing after # tries" {
		t.Fatalf("%+v", got)
	}
	classes := map[string]Signal{}
	for _, s := range h.st.Signals("p1", "", 1) {
		classes[s.Class+"/"+s.Reason+"/"+s.Tier] = s
	}
	for _, k := range []string{Denied + "/mail/helpers", Edited + "/mail/helpers", CheckFailed + "/the brief's own check did not pass/helpers", TaskFailed + "/gave up/helpers",
		OverBudget + "/used # of # tokens/helpers", OutsideScope + "/mail/helpers"} {
		if s, ok := classes[k]; !ok || !slices.Equal(s.Tasks, []string{c}) || s.Skill != "" {
			t.Errorf("%s: %+v in %v", k, s, classes)
		}
	}
	if classes[MovedUp+"/two_failures at local/helpers"].Count != 1 || classes[GateRefused+"/other/orchestrator"].Count != 1 {
		t.Errorf("an escalation belongs to the tier it left: %v", classes)
	}
	if s := h.st.Signals("p1", "2031-01-01T00:00:00Z", 1); len(s) != 0 {
		t.Error(s)
	}
}

func TestDraftingIsOffByDefaultAndRefusalsAreRecorded(t *testing.T) {
	h, tasks := ready(t, 1)
	evs, err := h.st.Propose(Config{}, "p1", draft(tasks))
	if err == nil || len(evs) != 1 || evs[0].Type != EvRefused {
		t.Fatal(evs, err)
	}
	h.put(evs[0])
	if len(h.st.Proposals("p1")) != 0 || len(h.st.Skills().List("p1")) != 1 {
		t.Error("a refused draft left something behind")
	}
}

func TestWhatADraftMayNotDo(t *testing.T) {
	h, tasks := ready(t, 1)
	with := func(f func(*Draft)) Draft { d := draft(tasks); f(&d); return d }
	txt := func(a, b string) Draft { return with(func(d *Draft) { d.Text = strings.Replace(d.Text, a, b, 1) }) }
	cases := map[string]Draft{
		"active at once":       txt("status: draft", "status: active"),
		"own verdict":          txt("eval: untested", "eval: passed"),
		"drops evidence":       txt("evidence: [command]\n", ""),
		"other author":         txt(agent, "kim"),
		"wrong parent":         txt("parent: 1.0.0", "parent: 0.9.0"),
		"lower version":        txt("version: 1.1.0", "version: 0.9.0"),
		"same version":         txt("version: 1.1.0", "version: 1.0.0"),
		"changes kind":         txt("kind: skill", "kind: playbook"),
		"asks for destructive": txt("tier: local", "needs: [destructive]\ntier: local"),
		"unknown field":        txt("tier: local", "gate: off\ntier: local"),
		"no reason":            with(func(d *Draft) { d.Why = "" }),
		"no tasks":             with(func(d *Draft) { d.Tasks = nil }),
		"invented task":        with(func(d *Draft) { d.Tasks = []string{"t_999"} }),
		"invented signal":      with(func(d *Draft) { d.Class = OverBudget }),
	}
	for _, target := range []string{"", "gate", "grants", "approval policy", "budget", "routing", "memory scope", "evaluation", "Skill"} {
		cases["target "+target] = with(func(d *Draft) { d.Target = target })
	}
	for name, d := range cases {
		evs, err := h.st.Propose(on, "p1", d)
		if err == nil || len(evs) != 1 || evs[0].Type != EvRefused {
			t.Errorf("%s: %v %v", name, evs, err)
			continue
		}
		h.put(evs[0])
	}
	if _, err := h.st.Propose(on, "p2", draft(tasks)); err == nil {
		t.Error("another profile's tasks were used as evidence")
	}
	if len(h.st.Skills().List("p1")) != 1 {
		t.Error("a refused draft reached the library")
	}
}

func TestLicenceStaysWithTheText(t *testing.T) {
	h := newHost(t)
	up := []string{"source: upstream", "licence: MIT", "notice: |\n  Copyright someone"}
	h.must(h.st.Skills().Record("p1", text("1.0.0", "active", "kim", "Old way.", up...)))
	id := h.task("p1", "fix@1.0.0", false, refused("x"))
	d := draft([]string{id})
	if _, err := h.st.Propose(on, "p1", d); err == nil {
		t.Error("the licence was dropped")
	}
	d.Text = text("1.1.0", "draft", agent, "New way.", append(up, "parent: 1.0.0")...)
	h.propose(d)
}

func TestProposalMarksWhatOnlyAPersonMayDecide(t *testing.T) {
	h, tasks := ready(t, 1)
	d := draft(tasks)
	d.Text = strings.Replace(strings.Replace(d.Text, "tier: local", "tier: deep\nneeds: [external-write]", 1), "[command]", "[command, output]", 1)
	p := h.propose(d)
	if !slices.Equal(p.PersonOnly, []string{"tier", "needs", "evidence"}) {
		t.Error(p.PersonOnly)
	}
	diff, _ := h.st.Diff("p1", p.ID)
	for _, want := range []string{"\n-tier: local\n", "\n+tier: deep\n+needs: [external-write]\n", "-Old way.\n+New way.\n", "\n name: fix\n"} {
		if !strings.Contains("\n"+diff, want) {
			t.Errorf("%q is not in\n%s", want, diff)
		}
	}
	if bad := h.st.Skills().Check(skill.Brief{Profile: "p1", Spec: core.Spec{Tier: core.TierDeep}, Evidence: []string{"command", "output"}}, []string{"fix@1.1.0"}); !strings.Contains(strings.Join(bad, " "), "draft") {
		t.Error("a draft can be attached", bad)
	}
	if _, err := h.st.Diff("p2", p.ID); err == nil {
		t.Error("another profile read the proposal")
	}
}

func TestAdoptWatchAndRollBack(t *testing.T) {
	h, tasks := ready(t, 5)
	h.propose(draft(tasks))
	p, r := h.evaluate(0.3, 0.9, 10, Kill{MinPassRate: 0.8, MaxCostRatio: 2})
	if r.Old.Passed != 15 || r.New.Passed != 45 || r.Old.Runs != 50 || !r.Clear || r.Killed != nil || !strings.Contains(r.Plain, "better") || p.Status != StatusEvaluated || math.Abs(r.New.Cost.Mean-0.01) > 1e-9 {
		t.Fatalf("%+v %+v", p, r)
	}
	for name, f := range map[string]func() (core.Event, error){
		"no hash":        func() (core.Event, error) { return h.st.Approve("p1", p.ID, "", "kim", "") },
		"forged hash":    func() (core.Event, error) { return h.st.Approve("p1", p.ID, hash("x"), "kim", "") },
		"by an agent":    func() (core.Event, error) { return h.st.Approve("p1", p.ID, p.Hash, agent, "") },
		"by nobody":      func() (core.Event, error) { return h.st.Approve("p1", p.ID, p.Hash, "", "") },
		"other profile":  func() (core.Event, error) { return h.st.Approve("p2", p.ID, p.Hash, "kim", "") },
		"early rollback": func() (core.Event, error) { return h.st.Rollback("p1", p.ID, "kim", "") },
	} {
		if _, err := f(); err == nil {
			t.Error(name, "went through")
		}
	}
	// Hand-made events meet the same rules.
	good, err := h.st.Approve("p1", p.ID, p.Hash, "kim", "good numbers")
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range [][2]string{{p.Hash, hash("x")}, {p.ID, "p_none"}, {`"kim"`, `"agent:x"`}, {p.ToHash, p.FromHash}} {
		ev := good
		ev.Payload = json.RawMessage(strings.Replace(string(good.Payload), change[0], change[1], 1))
		if h.try(ev) == nil {
			t.Error("a forged approval was applied:", string(ev.Payload))
		}
	}
	if h.version() != "1.0.0" {
		t.Fatal("changed before approval")
	}
	h.put(good)
	if h.version() != "1.1.0" || h.proposal().Status != StatusApproved || h.try(good) == nil {
		t.Fatal(h.version(), h.proposal().Status)
	}

	watch := func() Watch {
		t.Helper()
		w, err := h.st.Watch("p1", p.ID)
		if err != nil {
			t.Fatal(err)
		}
		return w
	}
	for range 17 {
		h.task("p1", "fix@1.0.0", true)
	}
	if w := watch(); w.Regressed || !strings.Contains(w.Plain, "nothing to compare") {
		t.Errorf("%+v", w)
	}
	h.task("p1", "fix@1.1.0", false)
	if w := watch(); w.Regressed || !strings.Contains(w.Plain, "could be chance") {
		t.Errorf("%+v", w)
	}
	for range 9 {
		h.task("p1", "fix@1.1.0", false)
	}
	if w := watch(); !w.Regressed || w.Before != (skill.Tally{Runs: 20, Passed: 17}) || w.After != (skill.Tally{Runs: 10, Passed: 0}) {
		t.Errorf("%+v", w)
	}
	if _, err := h.st.Rollback("p1", p.ID, agent, ""); err == nil {
		t.Error("an agent rolled back")
	}
	h.must(h.st.Rollback("p1", p.ID, "kim", "worse"))
	if h.version() != "1.0.0" || h.proposal().Status != StatusRolledBack {
		t.Error(h.version(), h.proposal().Status)
	}
	if _, ok := h.st.Skills().ByHash("p1", p.ToHash); !ok {
		t.Error("the text those tasks ran is gone")
	}

	again := NewState()
	for _, ev := range h.log {
		if err := again.Apply(ev); err != nil {
			t.Fatal(err)
		}
	}
	a, _ := h.st.Report("p1", p.ID)
	b, _ := again.Report("p1", p.ID)
	if string(js(h.st.Proposals("p1"))) != string(js(again.Proposals("p1"))) || string(js(a)) != string(js(b)) || string(js(h.st.Signals("p1", "", 1))) != string(js(again.Signals("p1", "", 1))) {
		t.Error("replay gives another state")
	}
}

func TestNewSkillAgainstNone(t *testing.T) {
	h, tasks := ready(t, 2)
	d := draft(tasks)
	d.Text = strings.Replace(strings.Replace(d.Text, "name: fix", "name: fresh", 1), "parent: 1.0.0\n", "", 1)
	p := h.propose(d)
	if p.From != "" || !slices.Equal(p.PersonOnly, []string{"new skill"}) {
		t.Fatalf("%+v", p)
	}
	p, r := h.evaluate(0, 1, 5, Kill{MinPassRate: 0.5})
	if r.Old.Passed != 0 || r.New.Passed != 10 {
		t.Fatalf("%+v", r)
	}
	h.must(h.st.Approve("p1", p.ID, p.Hash, "kim", ""))
	h.must(h.st.Rollback("p1", p.ID, "kim", ""))
	if _, ok := h.st.Skills().Current("p1", "fresh"); ok {
		t.Error("a rolled back new skill is still current")
	}
	if _, err := h.st.Propose(on, "p1", d); err == nil {
		t.Error("an agent brought back a retired skill")
	}
}

func TestKillCriterionIsFixedBeforeTheFirstRun(t *testing.T) {
	h, tasks := ready(t, 2)
	p := h.propose(draft(tasks))
	if _, err := h.st.Trial("p1", p.ID); err == nil {
		t.Error("runs before the criterion is set")
	}
	if _, err := h.st.Approve("p1", p.ID, p.Hash, "kim", ""); err == nil {
		t.Error("approved without an evaluation")
	}
	for name, f := range map[string]func() (core.Event, error){
		"by an agent":   func() (core.Event, error) { return h.st.Start("p1", p.ID, "basic", 5, Kill{}, agent) },
		"no such set":   func() (core.Event, error) { return h.st.Start("p1", p.ID, "none", 5, Kill{}, "kim") },
		"no runs":       func() (core.Event, error) { return h.st.Start("p1", p.ID, "basic", 0, Kill{}, "kim") },
		"too many":      func() (core.Event, error) { return h.st.Start("p1", p.ID, "basic", 101, Kill{}, "kim") },
		"negative rate": func() (core.Event, error) { return h.st.Start("p1", p.ID, "basic", 5, Kill{MinPassRate: -1}, "kim") },
		"other profile": func() (core.Event, error) { return h.st.Start("p2", p.ID, "basic", 5, Kill{}, "kim") },
	} {
		if _, err := f(); err == nil {
			t.Error(name, "started")
		}
	}
	other, err := h.st.Start("p1", p.ID, "basic", 5, Kill{MinPassRate: 0}, "kim")
	if err != nil {
		t.Fatal(err)
	}
	p, r := h.evaluate(0.8, 0.4, 5, Kill{MinPassRate: 0.9})
	if len(r.Killed) != 2 {
		t.Fatalf("%+v", r)
	}
	if h.try(other) == nil {
		t.Error("a softer criterion was accepted afterwards")
	}
	if _, err := h.st.Approve("p1", p.ID, p.Hash, "kim", ""); err == nil || !strings.Contains(err.Error(), "failed the criterion") {
		t.Error("a killed draft was approved", err)
	}
	h.must(h.st.Reject("p1", p.ID, p.Hash, "kim", "no"))
	if h.proposal().Status != StatusRejected || h.version() != "1.0.0" {
		t.Error("rejection")
	}
}

func TestEvaluationIsBlind(t *testing.T) {
	h, tasks := ready(t, 3)
	p := h.propose(draft(tasks))
	h.must(h.st.Start("p1", p.ID, "basic", 20, Kill{}, "kim"))
	w := newWorld(0.5, 0.5)
	h.run(p.ID, w)
	if len(w.attempts) != 120 || len(w.asked) != 120 {
		t.Fatal(len(w.attempts), len(w.asked))
	}
	labels := map[string]bool{}
	switches, olds := 0, 0
	for i, a := range w.attempts {
		labels[a.Label] = true
		shown := string(js(a))
		for _, tell := range []string{"1.0.0", "1.1.0", "draft", agent, "kim", p.FromHash[:12], p.ToHash[:12], "the right thing"} {
			if strings.Contains(shown, tell) {
				t.Fatalf("the runner sees %q in %s", tell, shown)
			}
		}
		old := strings.Contains(a.Skill, "Old")
		if old {
			olds++
		}
		if i > 0 && old != strings.Contains(w.attempts[i-1].Skill, "Old") {
			switches++
		}
	}
	// 59.5 switches are expected; 30 or 90 are five standard deviations away.
	if len(labels) != 120 || olds != 60 || switches < 30 || switches > 90 {
		t.Errorf("%d labels, %d old, %d switches", len(labels), olds, switches)
	}
	for _, q := range w.asked {
		if s := string(js(q)); strings.Contains(s, "way.") || strings.Contains(s, "skill") {
			t.Fatal("the judge sees the skill:", s)
		}
	}
}

func TestStoppedEvaluationCarriesOn(t *testing.T) {
	h, tasks := ready(t, 2)
	p := h.propose(draft(tasks))
	h.must(h.st.Start("p1", p.ID, "basic", 5, Kill{}, "kim"))
	tr, _ := h.st.Trial("p1", p.ID)
	full, n := errors.New("disk full"), 0
	w := newWorld(1, 1)
	err := tr.Run(context.Background(), w, w, 3, func(ev core.Event) error {
		if n++; n > 7 {
			return full
		}
		return h.try(ev)
	})
	if !errors.Is(err, full) {
		t.Fatal(err)
	}
	r, _ := h.st.Report("p1", p.ID)
	if r.Left != 13 || r.Old.Runs+r.New.Runs != 0 || r.Plain != "7 of 20 runs done." {
		t.Fatalf("numbers leaked before the end: %+v", r)
	}
	if _, err := h.st.Approve("p1", p.ID, h.proposal().Hash, "kim", ""); err == nil {
		t.Error("approved halfway")
	}
	if _, err := h.st.Start("p1", p.ID, "basic", 5, Kill{MaxDrop: 1}, "kim"); err == nil {
		t.Error("the criterion was changed halfway")
	}
	h.run(p.ID, w)
	if r, _ = h.st.Report("p1", p.ID); r.Left != 0 || r.Old.Runs != 10 || r.New.Runs != 10 {
		t.Fatalf("%+v", r)
	}
	// A result cannot be replaced or invented.
	last := h.log[len(h.log)-1]
	if h.try(last) == nil {
		t.Error("a result was counted twice")
	}
	last.Payload = json.RawMessage(strings.Replace(string(last.Payload), `"label":"`, `"label":"0`, 1))
	if h.try(last) == nil {
		t.Error("an invented label was counted")
	}
	tr, _ = h.st.Trial("p1", p.ID)
	if tr.Left() != 0 || tr.Run(context.Background(), w, w, 3, h.try) != nil {
		t.Error("a finished trial ran again")
	}
}

func TestChangedResultsNeedANewLook(t *testing.T) {
	h, tasks := ready(t, 1)
	seen := h.propose(draft(tasks))
	p, _ := h.evaluate(1, 1, 5, Kill{})
	if seen.Hash == p.Hash {
		t.Fatal("the hash ignores the results")
	}
	if _, err := h.st.Approve("p1", p.ID, seen.Hash, "kim", ""); err == nil {
		t.Error("approved without having seen the numbers")
	}
	// Someone changes the version in use between evaluation and approval.
	h.must(h.st.Skills().Record("p1", text("2.0.0", "active", "kim", "Third way.")))
	if _, err := h.st.Approve("p1", p.ID, p.Hash, "kim", ""); err == nil {
		t.Error("approved against a version no longer in use")
	}
}

func TestTaskSetOnlyGrows(t *testing.T) {
	h, tasks := ready(t, 3)
	set, _ := h.st.Set("p1", "basic")
	raw := func(c Case) json.RawMessage { return js(c) }
	add := func(prev, head string, c Case) core.Event {
		return event("p1", EvCaseAdded, CaseAdded{"basic", raw(c), prev, head})
	}
	weak := testCase("case-1")
	weak.Expect = "anything"
	fresh := testCase("fresh")
	for name, ev := range map[string]core.Event{
		"replace a case":    add(set.Head, headAfter(set.Head, raw(weak)), weak),
		"rewrite from zero": add("", headAfter("", raw(fresh)), fresh),
		"wrong head":        add(set.Head, hash("x"), fresh),
		"nothing expected":  add(set.Head, headAfter(set.Head, raw(Case{Name: "n", By: "x"})), Case{Name: "n", By: "x"}),
	} {
		if h.try(ev) == nil {
			t.Error(name, "was accepted")
		}
	}
	got, _ := h.st.Set("p1", "basic")
	got.Cases[0].Expect = "anything" // a caller's copy
	if again, _ := h.st.Set("p1", "basic"); again.Head != set.Head || again.Cases[0].Expect != "the right thing" {
		t.Error("the set changed")
	}
	out := testCase("mailer")
	out.Spec.Capabilities = []string{core.ClassExternalWrite}
	if _, err := h.st.AddCase("p1", "basic", out); err == nil {
		t.Error("a case that writes outside would really do so, many times")
	}

	// A case added after the start does not enter the running evaluation, and one by
	// the draft's author is pointed out.
	own := testCase("own")
	own.By = agent
	h.must(h.st.AddCase("p1", "basic", own))
	p := h.propose(draft(tasks))
	h.must(h.st.Start("p1", p.ID, "basic", 1, Kill{}, "kim"))
	h.must(h.st.AddCase("p1", "basic", testCase("late")))
	h.run(p.ID, newWorld(1, 1))
	r, _ := h.st.Report("p1", p.ID)
	if r.Cases != 4 || r.Old.Runs != 4 || r.ByAuthor != 1 || !strings.Contains(r.Plain, "author wrote 1 of the 4") || !strings.Contains(r.Plain, "even a perfect result") {
		t.Errorf("%+v", r)
	}
}

func TestExact(t *testing.T) {
	for _, c := range []struct {
		t    []table
		want float64
	}{
		{[]table{{4, 3, 4, 1}}, 34.0 / 70},       // Fisher's tea
		{[]table{{10, 1, 14, 11}}, 0.0027594562}, // the usual textbook table
		{[]table{{5, 0, 5, 5}}, 2.0 / 252},
		{[]table{{10, 5, 10, 5}}, 1},
		{[]table{{3, 0, 3, 0}}, 1},
		{[]table{{1, 0, 1, 1}, {1, 0, 1, 1}}, 0.5},       // 1/4 on each side
		{[]table{{5, 5, 5, 5}, {5, 0, 5, 0}}, 1},         // a hard and an easy case
		{[]table{{2, 2, 2, 2}, {5, 0, 5, 5}}, 2.0 / 252}, // the easy one adds nothing
	} {
		if got := exact(c.t); math.Abs(got-c.want) > 1e-7 {
			t.Errorf("%v: %.10f, want %.10f", c.t, got, c.want)
		}
	}
	if p := exact([]table{{1000, 500, 1000, 600}}); !(p > 0 && p < 1e-4) {
		t.Error("large tables:", p)
	}
}

func TestOpenProposalsAreBounded(t *testing.T) {
	h, tasks := ready(t, 1)
	for i := range MaxOpen {
		d := draft(tasks)
		d.Text = strings.Replace(d.Text, "version: 1.1.0", fmt.Sprintf("version: 1.1.%d", i), 1)
		h.propose(d)
	}
	d := draft(tasks)
	d.Text = strings.Replace(d.Text, "version: 1.1.0", "version: 1.2.0", 1)
	if _, err := h.st.Propose(on, "p1", d); err == nil {
		t.Error("no bound")
	}
}

func TestProposalSurvivesAStopBetweenItsEvents(t *testing.T) {
	h, tasks := ready(t, 1)
	evs, _ := h.st.Propose(on, "p1", draft(tasks))
	h.put(evs[0])
	evs, err := h.st.Propose(on, "p1", draft(tasks))
	if err != nil || len(evs) != 1 || evs[0].Type != EvProposed {
		t.Fatal(evs, err)
	}
	h.put(evs[0])
}
