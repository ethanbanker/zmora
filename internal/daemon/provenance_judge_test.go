package daemon

import (
	"context"
	"strings"
	"testing"
	"time"

	"zmora/internal/core"
	"zmora/internal/model"
)

// freeTask is a trusted owner's worker-tier task actually served by the
// free local model — chain fallback or a model lock. The tier label says
// worker; the authoring model is local, and provenance gates on that.
func freeTask(id string) core.Task {
	task := ownerTask(id)
	task.Steps = []core.Step{{N: 1, Provider: "steam-engine", Billing: core.BillingFree,
		Response: &core.ModelResponded{Step: 1, Model: "qwen4-caldera"}}}
	return task
}

// A free/local-authored skill stays a proposal, however trusted the
// task; the person approving it under Skills puts it in use, with its
// provenance on the record either way. Paid authorship adopts at once.
func TestSkillProvenanceGate(t *testing.T) {
	e, _ := fullEngine(t)
	write := skillWrite{Name: "local-trick", Description: "A trick the local model worked out.",
		Body: "Do the trick, then check it.", Why: "worked once", Needs: "read,work"}
	out, err := e.skillWriteTool(freeTask("t_free"), write)
	if err != nil || !strings.Contains(out, "proposal") || !strings.Contains(out, "free/local") ||
		!strings.Contains(out, "not in use until") {
		t.Fatalf("%q %v", out, err)
	}
	e.mu.Lock()
	_, inUse := e.learned.Skills().Current("ada", "local-trick")
	props := e.learned.Proposals("ada")
	e.mu.Unlock()
	if inUse {
		t.Fatal("free-authored skill went into use without a person")
	}
	if len(props) != 1 || !props[0].Authoring.Free() || props[0].Authoring.Model != "qwen4-caldera" {
		t.Fatalf("proposals = %+v", props)
	}
	if list, err := e.skillList(ownerTask("t_list"), ""); err != nil ||
		!strings.Contains(list, "local-trick@1.0.0 is a proposal") || !strings.Contains(list, "free/local") {
		t.Errorf("list = %q %v", list, err)
	}
	// The person approves: now it is in use, provenance intact.
	err = e.record(func() ([]core.Event, error) {
		return one(e.learned.AdoptUntried("ada", props[0].ID, props[0].Hash, "ada", "read it, it is right"))
	})
	if err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	cur, inUse := e.learned.Skills().Current("ada", "local-trick")
	e.mu.Unlock()
	if !inUse || cur.Authoring.Model != "qwen4-caldera" || !cur.Authoring.Free() {
		t.Fatalf("adopted = %+v inUse=%v", cur, inUse)
	}

	// Paid-authored, same trusted scope: in use at once, provenance kept.
	write.Name = "paid-trick"
	out, err = e.skillWriteTool(ownerTask("t_paid"), write)
	if err != nil || !strings.Contains(out, "kept and in use") {
		t.Fatalf("%q %v", out, err)
	}
	e.mu.Lock()
	cur, inUse = e.learned.Skills().Current("ada", "paid-trick")
	e.mu.Unlock()
	if !inUse || !cur.Authoring.Paid() || cur.Authoring.Model != "claude-sonnet" {
		t.Fatalf("paid adopted = %+v inUse=%v", cur, inUse)
	}
	if list, err := e.skillList(ownerTask("t_list"), "paid-trick"); err != nil ||
		!strings.Contains(list, "paid, subscription") {
		t.Errorf("read = %q %v", list, err)
	}
}

// A free/local-authored plugin cards for the person even when it is pure
// local compute from a trusted owner's task; approving the card installs
// exactly it, with provenance on the record.
func TestFreeAuthoredPluginCards(t *testing.T) {
	e, _ := autonomyEngine(t)
	task := registeredOwnerTask(e, "t_freeplugin", "ada", true)
	task.Steps = freeTask(task.ID).Steps
	e.mu.Lock()
	e.tasks[task.ID] = task
	e.mu.Unlock()
	done := make(chan error, 1)
	go func() {
		_, err := e.pluginWriteTool(context.Background(), task,
			core.Call{CallID: "c_freeplugin", Tool: "plugin_write", Class: core.ClassWork}, wordWrite())
		done <- err
	}()
	deadline := time.Now().Add(3 * time.Second)
	for len(e.Cards(task.ID)) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	cards := e.Cards(task.ID)
	if len(cards) != 1 || !strings.Contains(cards[0].Text, "free/local") ||
		!strings.Contains(cards[0].Text, "qwen4-caldera") {
		t.Fatalf("cards = %+v", cards)
	}
	if _, ok := e.cfg.Settings.PluginOf("ada", "word-tools"); ok {
		t.Fatal("free-authored plugin installed before the card was answered")
	}
	if err := e.installPendingPlugin("ada", task.ID, "c_freeplugin"); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	p, ok := e.cfg.Settings.PluginOf("ada", "word-tools")
	if !ok || p.CardFree || !p.Author.Free() || p.Author.Model != "qwen4-caldera" {
		t.Fatalf("installed = %+v ok=%v", p, ok)
	}
	if list, err := e.pluginList(task, ""); err != nil || !strings.Contains(list, "free/local") {
		t.Errorf("list = %q %v", list, err)
	}
	if got := e.pluginSummary("ada"); len(got) != 1 || got[0].Author.Model != "qwen4-caldera" {
		t.Errorf("summary = %+v", got)
	}
}

// Frontier verification: substantial local work is judged even when a
// command verifies part of it; orchestrator/deep skip by default, and the
// person's switch turns it off entirely or on for every tier.
func TestJudgeDefaultOnForLocalLightOnly(t *testing.T) {
	e, _ := autonomyEngine(t)
	setChains := func(judgeSwitch string) {
		t.Helper()
		err := e.cfg.Settings.Update(func(c *model.Config) error {
			c.Providers = []model.Provider{{ID: "paid-api", Name: "Paid", Kind: "compatible",
				Owner: "ada", Billing: model.Metered, URL: "http://127.0.0.1:8081", Slots: 2}}
			c.Chains = map[string]map[string]model.Chain{"ada": {
				core.TierOrchestrator: {OnFallback: model.Tell, Steps: []model.Step{{Provider: "paid-api", Model: "claude-sonnet"}}},
				core.RoleJudge:        {OnFallback: model.Tell, Switch: judgeSwitch},
			}}
			return nil
		}, nil)
		if err != nil {
			t.Fatal(err)
		}
	}
	task := func(verification string) core.Task {
		return core.Task{Profile: "ada", Spec: core.Spec{Goal: "fix code in main.go, reviewer checks diff", Brief: "b", Output: "main.go", Verification: verification}}
	}
	setChains("") // nobody chose: the default
	for _, tc := range []struct {
		tier, verification string
		want               bool
	}{
		{core.TierHelpers, "read it and see", true},
		{core.TierSmall, "", true},
		{core.TierHelpers, "$ go test ./...", true}, // substantial code work: command + frontier review (Jan 1 2027)
		{core.TierOrchestrator, "", false},          // paid tier, default does not judge
		{core.TierDeep, "", false},
		{core.TierOrchestrator, "", false},
	} {
		if got := e.judges(task(tc.verification), tc.tier); got != tc.want {
			t.Errorf("default judges(%s, %q) = %v, want %v", tc.tier, tc.verification, got, tc.want)
		}
	}
	checker := core.Task{Profile: "ada", Spec: core.Spec{
		Goal: "Independent check of dog photo results", Output: core.ReadOnly,
		Brief: "Return each result keep or drop with a reason. No gallery.",
		Verification: "Every result has a keep or drop mark",
		Capabilities: []string{core.ClassExternalRead}}}
	if e.judges(checker, core.TierHelpers) {
		t.Error("default judge judges the keep/drop checker itself")
	}
	setChains(model.Off)
	if e.judges(task(""), core.TierHelpers) {
		t.Error("judge off still judges local work")
	}
	setChains(model.On) // the person's explicit choice: every tier, as before
	if !e.judges(task(""), core.TierOrchestrator) || !e.judges(task(""), core.TierHelpers) {
		t.Error("judge explicitly on does not judge")
	}
	if !e.judges(task("$ true"), core.TierOrchestrator) {
		t.Error("explicit judge on does not judge command-verified work")
	}
	// No model to judge on: the default does not block work.
	err := e.cfg.Settings.Update(func(c *model.Config) error {
		c.Chains = map[string]map[string]model.Chain{"ada": {}}
		return nil
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if e.judges(task(""), core.TierHelpers) {
		t.Error("default judge with no chain blocks local work")
	}
}

// The Settings form can say all three judge states, and only the
// explicit ones are written down.
func TestJudgeSwitchFormStates(t *testing.T) {
	role, _ := model.RoleOf(core.RoleJudge)
	for value, want := range map[string]string{"default": "", "on": model.On, "off": model.Off} {
		ch, err := parseChain(func(k string) string {
			if k == "switch" {
				return value
			}
			return ""
		}, role)
		if err != nil || ch.Switch != want {
			t.Errorf("switch %q -> %q, %v; want %q", value, ch.Switch, err, want)
		}
	}
}

// A judge failure reaches the parent flagged, with reasons, even when
// the child ended without a result to show.
func TestJudgeVerdictReachesParent(t *testing.T) {
	e, _ := autonomyEngine(t)
	child := core.Task{ID: "t_child", Profile: "ada", State: core.StateBlocked, Tier: core.TierHelpers,
		Reason: core.ReasonJudge, Detail: "nobody could look it over",
		Asides: map[string]core.Aside{"judge/3": {Done: true, Pass: false,
			Used: "the report claims a file that is not there", Model: "claude-sonnet"}}}
	e.mu.Lock()
	e.tasks[child.ID] = child
	e.mu.Unlock()
	got := e.results([]core.Child{{ID: "t_child", Goal: "count the words"}})
	if len(got) != 1 || got[0].Judge != core.JudgedFail ||
		!strings.Contains(got[0].JudgeWhy, "not there") || got[0].JudgeModel != "claude-sonnet" {
		t.Fatalf("results = %+v", got)
	}
}
