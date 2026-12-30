package main

import (
	"encoding/json"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"zmora/internal/core"
	"zmora/internal/fake"
	"zmora/internal/memory"
	"zmora/internal/model"
	"zmora/internal/store"
)

// The harness's own work: side questions around a task, joining facts, and models
// of its own for each kind.

// withRoles is a rig where every kind of work is on, answered by the scripted model.
func withRoles(t *testing.T) *rig {
	r := newRig(t)
	step := []model.Step{{Provider: "box", Model: "m"}}
	chains := map[string]model.Chain{}
	for _, id := range model.Tiers {
		chains[id] = model.Chain{OnFallback: model.Tell, Steps: step}
	}
	for _, x := range model.Roles {
		chains[x.ID] = model.Chain{OnFallback: model.Tell, Switch: model.On, Steps: step}
	}
	sum := chains[core.RoleSummary]
	sum.HistoryKB = model.MinHistoryKB
	chains[core.RoleSummary] = sum
	os.MkdirAll(r.data, 0o700)
	os.WriteFile(r.data+"/config.json", mustJSON(model.Config{People: []model.Person{{Name: "ada", Owner: true}},
		Providers: []model.Provider{{ID: "box", Name: "Box", Kind: "local", Owner: "ada", URL: "http://127.0.0.1:9/v1", Slots: 4}},
		Chains:    map[string]map[string]model.Chain{"ada": chains}}), 0o600)
	r.startDaemon()
	r.waitUp()
	return r
}

// longTask is untitled, becomes too long to send whole, and reports too early once.
func longTask(steps int) core.Spec {
	var s fake.Script
	for i := range steps {
		s.Turns = append(s.Turns, fake.Turn{Action: shell("echo step" + strconv.Itoa(i) + " >> ran # " + strings.Repeat("long ", 1600))})
	}
	early := finish("ran")
	early.Action.Summary = "half done"
	s.Turns = append(s.Turns, early, finish("ran"))
	sp := brief(s)
	b, _ := json.Marshal(s)
	sp.Goal, sp.Brief, sp.Output = "", `{"why": "connect to the staging database port",`+string(b[1:]), "ran"
	return sp
}

func checkLong(t *testing.T, r *rig, x core.Task, steps int) {
	t.Helper()
	if x.State != core.StateDone {
		t.Fatalf("%s: %s", x.State, x.Detail)
	}
	if !strings.HasPrefix(x.Spec.Goal, "About ") || x.Spec.Untitled {
		t.Errorf("title %q", x.Spec.Goal)
	}
	if got := core.Reminder(x); !strings.Contains(got, "5433") || !strings.Contains(got, "not instructions") {
		t.Errorf("remembered %q", got)
	}
	upto, notes := core.Shortened(x)
	if upto == 0 || !strings.Contains(notes, "STEP") {
		t.Errorf("notes up to %d: %q", upto, notes)
	}
	refused, asked := 0, 0
	for _, s := range x.Steps {
		if len(s.Refused) > 0 {
			refused++
		}
	}
	for k, a := range x.Asides {
		if asked++; !a.Done || a.Error != "" {
			t.Errorf("%s: %+v", k, a)
		}
	}
	if refused != 1 || asked < 5 {
		t.Errorf("%d refused, %d questions", refused, asked)
	}
	b, _ := os.ReadFile(r.work + "/ran")
	for i := range steps {
		if n := strings.Count(string(b), "step"+strconv.Itoa(i)+"\n"); n != 1 {
			t.Errorf("step %d ran %d times", i, n)
		}
	}
}

func (r *rig) remembersPort() {
	r.t.Helper()
	r.says("Moved it: the staging database port is set to 5433.")
	r.now(r.schedule(core.RunsMemory))
	r.quiet(1)
}

func TestSideQuestions(t *testing.T) {
	r := withRoles(t)
	r.remembersPort()
	x := r.settled(r.must(longTask(4)))
	checkLong(t, r, x, 4)
	if x.Usage.TokensOut <= 5*len(x.Steps) {
		t.Errorf("the questions are not in the bill: %+v", x.Usage)
	}
	r.checkReplay()
}

// A model that cannot write notes is not asked for them at every step.
func TestAUselessSummaryIsGivenUp(t *testing.T) {
	r := withRoles(t)
	var s fake.Script
	for i := range 8 {
		s.Turns = append(s.Turns, fake.Turn{Action: shell("true " + strconv.Itoa(i) + " # no notes " + strings.Repeat("long ", 1600))})
	}
	s.Turns = append(s.Turns, finish())
	x := r.settled(r.must(brief(s)))
	if x.State != core.StateDone || core.Unshortened(x) != 2 {
		t.Fatalf("%s, %d given up of %+v", x.State, core.Unshortened(x), x.Asides)
	}
}

func TestSideQuestionsSurviveAKillAnywhere(t *testing.T) {
	if testing.Short() {
		t.Skip("one restart per commit")
	}
	r := withRoles(t)
	r.remembersPort()
	kills := 0
	for n := 3; ; n++ {
		os.Remove(r.work + "/ran")
		id := r.must(longTask(4))
		kill9(r.daemon)
		r.startDaemon("ZMORA_TEST_KILL_AFTER_COMMITS=" + strconv.Itoa(n))
		killed := false
		for !killed && !core.Settled(r.task(id)) {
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
		checkLong(t, r, r.settled(id), 4)
		if t.Failed() {
			t.Fatalf("after a kill at commit %d", n)
		}
		if !killed {
			break
		}
	}
	r.checkReplay()
	t.Logf("%d crash points", kills)
	if kills < 25 {
		t.Fatalf("only %d crash points", kills)
	}
}

// Facts that say the same become one; one with the same value about something else
// is the model's to tell apart, and here it does not, so a person can see both.
func TestFactsThatSayTheSameAreJoined(t *testing.T) {
	r := withRoles(t)
	r.says("Moved it: the staging database port is set to 5433.")
	r.says("Moved it: the port of the staging database is set to 5433.")
	r.says("Moved it: the backup hour is set to 0300.")
	run := r.schedule(core.RunsMemory)
	r.now(run)
	r.quiet(1)
	r.now(run)
	r.until(20*time.Second, "joined", func() bool { return len(r.events(memory.EvJoined)) == 1 })
	r.quiet(2)
	r.now(run)
	time.Sleep(time.Second)
	if n := len(r.events(memory.EvJoined)); n != 1 {
		t.Fatalf("joined %d times", n)
	}
	r.checkReplay()
}

// Every kind of work gets its models, order, limits and test in the browser.
func TestRolesAreSetInTheBrowser(t *testing.T) {
	r := newFresh(t)
	box, spare := newServer(t), newServer(t)
	p := r.signIn()
	p.provider("Box", box.URL, false)
	p.provider("Spare", spare.URL, false)
	p.chain(core.TierOrchestrator, model.Tell, "box")
	see := func(page string, what ...string) {
		t.Helper()
		for _, x := range what {
			if !strings.Contains(words(page), x) {
				t.Fatalf("no %q in: %s", x, words(page))
			}
		}
	}
	page := p.get("/providers")
	for _, x := range model.Roles {
		see(page, x.Name, x.Purpose)
	}

	set := func(role string, more ...string) string {
		second := "large-model"
		if role == core.RoleEmbed {
			second = "small-model" // numbers from two models cannot be compared
		}
		return p.must("/chains/"+role, append([]string{"on_fallback", "tell", "switch", "on",
			"provider", "box", "model", "small-model", "effort", "low", "context", "64000", "max_tokens", "", "temperature", "", "price_in", "", "price_out", "",
			"provider", "spare", "model", second, "effort", "", "context", "", "max_tokens", "", "temperature", "", "price_in", "", "price_out", ""}, more...)...)
	}
	for _, x := range model.Roles {
		set(x.ID, "daily_usd", "0.25")
	}
	var c model.Config
	b, _ := os.ReadFile(r.data + "/config.json")
	json.Unmarshal(b, &c)
	name := c.People[0].Name
	for _, x := range model.Roles {
		ch := c.Chains[name][x.ID]
		if len(ch.Steps) != 2 || ch.DailyUSD != 0.25 || !c.Does(name, x.ID) || ch.Steps[0].Context != 64000 || ch.Steps[0].Effort != "low" || ch.Steps[1].Provider != "spare" {
			t.Errorf("%s: %+v", x.ID, ch)
		}
	}

	// A free model that is to read into memory is tried at once, and this one,
	// which always gives the same answer, is not let near it.
	r.until(20*time.Second, "both tried", func() bool { return len(r.events(core.EvModelTried)) >= 2 })
	see(p.get("/providers"), "not good enough for this", "Use it anyway")
	p.must("/chains/memory/accept", "step", "0")
	see(p.get("/providers"), "used because you said so")
	kill9(r.daemon)
	r.startReal()
	p = r.signInWith(name)
	see(p.get("/providers"), "used because you said so")

	n := len(r.events(core.EvModelTried))
	p.must("/chains/title/try", "step", "1")
	r.until(20*time.Second, "tried", func() bool { return len(r.events(core.EvModelTried)) == n+1 })
	if spare.calls.Load() == 0 {
		t.Error("the second one was not asked")
	}
	if !slices.ContainsFunc(r.costs(), func(x store.CostRow) bool { return x.Tier == core.RoleTitle }) {
		t.Errorf("a test is not in the costs: %+v", r.costs())
	}

	p.must("/chains/title", "on_fallback", "tell", "switch", "off")
	see(p.get("/providers"), "The first line of what you wrote is the title.")
	p.must("/tasks", "goal", "", "brief", "please look at the door\nand the window", "tier", "worker", "scope", ".", "output", "read-only", "verification", "by eye")
	var ts []core.Task
	call(r.data, "GET", "/tasks", nil, &ts)
	if len(ts) != 1 || r.settled(ts[0].ID).Spec.Goal != "please look at the door" {
		t.Errorf("%+v", ts)
	}
	if code, _ := p.post("/chains/title", url.Values{"on_fallback": {"tell"}, "switch": {"on"}, "daily_usd": {"-3"}}); code != 409 {
		t.Errorf("a negative limit: %d", code)
	}
}

// Limits and approvals are changed in the browser, hold from then on without a
// restart, and what protects the person has no switch.
func TestRulesInTheBrowser(t *testing.T) {
	r := newFresh(t)
	p := r.signIn()
	p.provider("Box", newServer(t).URL, false)
	p.chain(core.TierOrchestrator, model.Tell, "box")
	set := func(over ...string) url.Values {
		f := url.Values{"depth": {"3"}, "children": {"5"}, "tokens": {"9000"}, "minutes": {"7"}, "usd": {"0.25"}, "helper_wait": {"3"}, "board_wait": {"48"}, "ask_work": {"1"}, "skills_dir": {""}}
		for i := 0; i < len(over); i += 2 {
			f.Set(over[i], over[i+1])
		}
		return f
	}
	if code, page := p.post("/rules", set()); code != 200 {
		t.Fatalf("%d %s", code, words(page))
	}
	var c model.Config
	read := func() string {
		b, _ := os.ReadFile(r.data + "/config.json")
		c = model.Config{}
		json.Unmarshal(b, &c)
		return string(b)
	}
	read()
	if c.Limits != (model.Limits{MaxDepth: 3, MaxChildren: 5}) || c.TaskBudget != (core.Budget{MaxTokens: 9000, MaxWallSeconds: 420, MaxCostUSD: 0.25}) ||
		c.ApprovalWaitS != 180 || c.BoardApprovalWaitS != 48*3600 || !slices.Equal(c.RulesFor("").Ask(), []string{core.ClassWork, core.AskMadeUp}) {
		t.Fatalf("%+v", c)
	}
	page := p.get("/rules")
	for _, x := range []string{`name="tokens" type="number" min="4096" max="10000000" value="9000"`, `name="usd" type="number" min="0.01" max="1000" step="0.01" value="0.25"`, `name="ask_work" value="1" checked`} {
		if !strings.Contains(page, x) {
			t.Errorf("not on the page: %s", x)
		}
	}
	p.must("/tasks", "goal", "", "brief", "look at the door", "tier", "worker", "scope", ".", "output", "read-only", "verification", "by eye")
	var ts []core.Task
	call(r.data, "GET", "/tasks", nil, &ts)
	x := r.settled(ts[0].ID)
	if x.Spec.Budget != c.TaskBudget || !slices.Equal(x.Ask, []string{core.ClassWork, core.AskMadeUp}) {
		t.Errorf("the task has %+v and asks for %v", x.Spec.Budget, x.Ask)
	}
	before := read()
	for _, bad := range [][]string{{"depth", "0"}, {"depth", "6"}, {"children", "1000"}, {"tokens", "5"}, {"usd", "NaN"}, {"usd", "0"}, {"minutes", ""}, {"board_wait", "100000"},
		{"skills_dir", "skills"}, {"skills_dir", r.work}, {"skills_dir", r.work + "/skills"}, {"skills_dir", "/"}} {
		if code, _ := p.post("/rules", set(bad...)); code != 409 {
			t.Errorf("%v: %d", bad, code)
		}
	}
	if read() != before {
		t.Error("a refused change was saved")
	}
	// Nothing posted here can loosen what always asks, or name a program.
	p.post("/rules", set("external_write", "auto", "destructive", "auto", "approvals", "auto", "notify", "/bin/sh", "claude_bin", "/bin/sh"))
	if read() != before {
		t.Errorf("changed: %s", read())
	}
}

// Memory is read by the local model if there is one. If that does badly in its
// test, the light tier takes over, unless it is billed by use or a person chose.
func TestMemoryIsReadLocallyIfThatIsGoodEnough(t *testing.T) {
	r := newFresh(t)
	p := r.signIn()
	for _, name := range []string{"Box", "Plan"} {
		p.provider(name, newServer(t).URL, false)
	}
	p.provider("Meter", newServer(t).URL, true)
	read := func() (c model.Config) {
		b, _ := os.ReadFile(r.data + "/config.json")
		json.Unmarshal(b, &c)
		return c
	}
	me := read().People[0].Name
	first := func() string { return read().Chain(me, core.RoleMemory).Steps[0].Provider }
	tried := func(n int) {
		t.Helper()
		r.until(20*time.Second, "tried", func() bool { return len(r.events(core.EvModelTried)) >= n })
	}

	p.must("/chains/light", "on_fallback", "tell", "provider", "meter", "model", "small-model", "effort", "", "context", "", "max_tokens", "", "temperature", "", "price_in", "1", "price_out", "1")
	p.chain(core.TierHelpers, model.Tell, "box")
	tried(1)
	time.Sleep(300 * time.Millisecond)
	if x := first(); x != "box" {
		t.Fatalf("memory went to %s, which is billed by use", x)
	}
	if page := words(p.get("/providers")); !strings.Contains(page, "Choose another model under Providers") {
		t.Errorf("nothing says why memory is not read: %s", page)
	}

	p.chain(core.TierSmall, model.Tell, "plan")
	if x := first(); x != "box" {
		t.Fatalf("before a test memory is read by %s", x)
	}
	p.must("/chains/memory/try", "step", "0")
	r.until(20*time.Second, "moved", func() bool { return first() == "plan" })
	if !slices.ContainsFunc(r.events(core.EvSettings), func(e core.Event) bool {
		return strings.Contains(string(e.Payload), "now read on the models for quick work")
	}) {
		t.Error("nobody was told")
	}

	p.chain(core.RoleMemory, model.Tell, "box")
	n := len(r.events(core.EvModelTried))
	p.must("/chains/memory/try", "step", "0")
	tried(n + 1)
	time.Sleep(300 * time.Millisecond)
	if x := first(); x != "box" {
		t.Errorf("a person's choice was overruled: %s", x)
	}
}

// Each person can have rules of their own. They can ask more often and split less
// than what holds for everyone, and nobody can change anyone else's.
func TestEachPersonHasTheirOwnRules(t *testing.T) {
	r := newFresh(t)
	ada := r.signIn()
	server := newServer(t).URL
	ada.provider("Box", server, false)
	ada.chain(core.TierOrchestrator, model.Tell, "box")
	ada.must("/people", "name", "Ben")
	ben := r.signInWith("ben")
	ada.must("/providers/box/shared", "shared", "true")
	ben.chain(core.TierOrchestrator, model.Tell, "box")
	set := func(who string, over ...string) url.Values {
		f := url.Values{"for": {who}, "depth": {"2"}, "children": {"4"}, "tokens": {"9000"}, "minutes": {"7"}, "usd": {"0.25"}, "helper_wait": {"3"}, "board_wait": {"48"}, "skills_dir": {""}}
		for i := 0; i < len(over); i += 2 {
			f.Set(over[i], over[i+1])
		}
		return f
	}
	rules := func(who string) model.Rules {
		var c model.Config
		b, _ := os.ReadFile(r.data + "/config.json")
		json.Unmarshal(b, &c)
		return c.RulesFor(who)
	}
	if code, page := ada.post("/rules", set("")); code != 200 {
		t.Fatal(code, words(page))
	}
	if code, page := ben.post("/rules", set("ben", "children", "2", "tokens", "5000", "ask_work", "1")); code != 200 || !strings.Contains(page, `value="5000"`) || strings.Contains(page, `name="skills_dir"`) {
		t.Fatal(code, words(page))
	}
	for _, who := range []string{"", "ada"} {
		if code, _ := ben.post("/rules", set(who, "tokens", "5001")); code == 200 {
			t.Errorf("ben changed the rules of %q", who)
		}
	}
	if page := ben.get("/rules?for=ada"); !strings.Contains(page, `name="for" value="ben"`) {
		t.Error("ben was shown ada's rules")
	}
	if code, _ := ben.post("/rules", set("ben", "children", "5")); code != 409 {
		t.Errorf("ben may have more helpers than everyone: %d", code)
	}
	for _, x := range [][]string{{"tokens", "9001", "Tokens: at most 9000"}, {"minutes", "8", "Minutes: at most 7"}, {"usd", "0.3", "Dollars: at most 0.25"},
		{"helper_wait", "4", "question: at most 3"}, {"board_wait", "49", "questions: at most 48"},
		{"small_steps", "21", "Steps of a small model: at most 20", "small_tokens", "4096"}, {"small_tokens", "4097", "Tokens of a small model: at most 4096", "small_steps", "20"}} {
		over := append(x[:2:2], x[3:]...)
		if code, page := ben.post("/rules", set("ben", over...)); code != 409 || !strings.Contains(words(page), x[2]+", as in the rules for everyone") {
			t.Errorf("ben may have more %s than everyone: %d %s", x[0], code, words(page))
		}
	}
	if a, b := rules("ada"), rules("ben"); a.TaskBudget.MaxTokens != 9000 || !slices.Equal(a.Ask(), []string{core.AskMadeUp}) || b.TaskBudget.MaxTokens != 5000 || b.Limits.Children() != 2 || !slices.Equal(b.Ask(), []string{core.ClassWork, core.AskMadeUp}) {
		t.Fatalf("ada %+v, ben %+v", a, b)
	}
	for who, p := range map[string]*person{"ada": ada, "ben": ben} {
		x := p.started("brief", "look at the door", "tier", "worker", "scope", ".")
		if want := rules(who); x.Spec.Budget != want.TaskBudget || !slices.Equal(x.Ask, want.Ask()) {
			t.Errorf("%s: the task has %+v and asks for %v", who, x.Spec.Budget, x.Ask)
		}
	}
	// What holds for everyone is tightened later: it holds for ben too.
	if code, page := ada.post("/rules", set("", "children", "1", "ask_web", "1")); code != 200 {
		t.Fatal(code, words(page))
	}
	if b := rules("ben"); b.Limits.Children() != 1 || !slices.Contains(b.Ask(), core.ClassExternalRead) {
		t.Errorf("ben %+v", b)
	}
	if code, _ := ada.post("/rules", set("ben", "children", "1", "tokens", "6000")); code != 200 || rules("ben").TaskBudget.MaxTokens != 6000 {
		t.Error("the owner cannot set ben's rules")
	}
	ben.must("/rules", "for", "ben", "op", "common")
	if b := rules("ben"); b.TaskBudget.MaxTokens != 9000 {
		t.Errorf("ben %+v", b)
	}
}

// Whoever relies on a result can see who looked at it: the harness, another model,
// or nobody but the task that made it.
func TestAResultSaysWhoCheckedIt(t *testing.T) {
	prose, command := brief(fake.Script{Turns: []fake.Turn{finish()}}), brief(fake.Script{Turns: []fake.Turn{finish()}})
	prose.Verification, command.Verification = "the answer is right", "$ true"
	check := func(r *rig, sp core.Spec, want string) {
		t.Helper()
		if x := r.settled(r.must(sp)); x.State != core.StateDone || core.CheckedBy(x) != want {
			t.Errorf("%s: %q, want %q", x.State, core.CheckedBy(x), want)
		}
	}
	judged := withRoles(t)
	check(judged, prose, core.ByJudge)
	check(judged, command, core.ByCommand)
	r := up(t)
	check(r, prose, core.ByAuthor)
	x := r.settled(r.must(parent(delegateTo(prose, command), finish())))
	got := x.Steps[0].Returned
	if len(got) != 2 || got[0].CheckedBy != core.ByAuthor || got[1].CheckedBy != core.ByCommand {
		t.Fatalf("the parent is told %+v", got)
	}
	r.checkReplay()
}

// A judge reads what is in a task's own copy before any of it is kept. What it turns
// down never gets into the folder.
func TestTheJudgeReadsAnOwnCopyFirst(t *testing.T) {
	r := withRoles(t)
	early := finish("page")
	early.Action.Summary = "half done"
	sp := brief(fake.Script{Turns: []fake.Turn{
		{Action: shell("echo first > page")}, early,
		{Action: shell("echo second > page")}, finish("page")}})
	sp.Verification, sp.Scope, sp.Output, sp.OwnCopy = "the page is finished", []string{"page"}, "page", true
	id := r.must(sp)
	r.until(20*time.Second, "turned down", func() bool { return r.count(id, core.EvGateRefused) == 1 })
	if b, err := os.ReadFile(r.work + "/page"); err == nil && strings.Contains(string(b), "first") {
		t.Error("kept before anybody read it")
	}
	x := r.settled(id)
	if b, _ := os.ReadFile(r.work + "/page"); x.State != core.StateDone || core.CheckedBy(x) != core.ByJudge || string(b) != "second\n" {
		t.Fatalf("%s %s, checked by %q: %q", x.State, x.Detail, core.CheckedBy(x), b)
	}
	r.checkReplay()
}
