package model

import (
	"encoding/json"
	"strings"
	"testing"

	"zmora/internal/core"
)

// Capability split (Dec 30, measured): one provider, two models,
// per-model caps. Small-model work starts on the smaller sibling
// (small-first) and spills there when the big model is full; hard
// work queues for the big model instead of overflowing onto the
// lesser one (blind overflow: 0.97 to 0.83). Dispatch never crosses
// providers (that would change billing), never overrides an ask/stop
// chain, never moves a locked or running task.
func TestChooseSpill(t *testing.T) {
	srv := modelServer(t, nil)
	cfg := twoModels(srv.URL)
	cfg.Providers[0].Slots = 16
	cfg.Providers[0].ModelSlots = map[string]int{"caldera": 8, "nine": 8}
	cfg.Chains["ada"][core.TierHelpers].Steps[0].Context = 65536
	cfg.Chains["ada"][core.TierHelpers].Steps[1].Context = 16384
	cfg.Chains["ada"][core.TierHelpers].Steps[1].Effort = "off"
	r := open(t, cfg)
	fullCaldera := func(provider, model string) bool { return provider == "box" && model == "caldera" }
	helper := func() core.Task {
		t := localTask()
		t.Spec.ParentID = "t_parent"
		t.Spec.Output = core.ReadOnly
		t.Spec.Playbook = "extraction"
		return t
	}

	c, note, err := r.ChooseSpill(helper(), core.TierHelpers, nil, true, fullCaldera)
	if err != nil || c.Provider != "box" || c.Model != "nine" || !strings.Contains(note, "spilled to nine") {
		t.Fatalf("spill = %+v note %q, %v; want box/nine spilled", c, note, err)
	}
	// Nothing full: small-first — suitable work starts on the small
	// model anyway, freeing the big one.
	c, note, err = r.ChooseSpill(helper(), core.TierHelpers, nil, true, func(string, string) bool { return false })
	if err != nil || c.Model != "nine" || !strings.Contains(note, "small-first to nine") {
		t.Fatalf("small-first = %+v note %q, %v", c, note, err)
	}
	// A running task keeps its seat, however suitable.
	c, note, err = r.ChooseSpill(helper(), core.TierHelpers, nil, false, fullCaldera)
	if err != nil || c.Model != "caldera" || note != "" {
		t.Fatalf("running = %+v note %q, %v; want caldera, no note", c, note, err)
	}
	// Both box models full: no spill to the spare provider.
	c, note, err = r.ChooseSpill(helper(), core.TierHelpers, nil, true,
		func(provider, model string) bool { return provider == "box" })
	if err != nil || c.Model != "caldera" || !strings.Contains(note, "waiting for a free caldera slot") {
		t.Fatalf("both-full = %+v note %q, %v; want queue on caldera", c, note, err)
	}
	// Seat affinity: the spilled model can be picked directly.
	if c, ok := r.PickModel(localTask(), core.TierHelpers, "box", "nine", nil); !ok || c.Model != "nine" {
		t.Fatalf("PickModel nine = %+v, %v", c, ok)
	}
	if cap, ok := r.ModelCap("box", "caldera"); !ok || cap != 8 {
		t.Fatalf("ModelCap caldera = %d, %v", cap, ok)
	}
	// An ask-on-fallback chain does not spill.
	cfg.Chains["ada"][core.TierHelpers] = Chain{OnFallback: Ask,
		Steps: cfg.Chains["ada"][core.TierHelpers].Steps}
	r2 := open(t, cfg)
	c, note, err = r2.ChooseSpill(helper(), core.TierHelpers, nil, true, fullCaldera)
	if err != nil || c.Model != "caldera" || note != "" {
		t.Fatalf("ask chain = %+v note %q, %v; want no spill", c, note, err)
	}
	// A locked task does not spill.
	locked := helper()
	locked.Spec.LockedProvider, locked.Spec.LockedModel = "box", "caldera"
	c, note, err = r.ChooseSpill(locked, core.TierHelpers, nil, true, fullCaldera)
	if err != nil || c.Model != "caldera" || note != "" {
		t.Fatalf("locked = %+v note %q, %v; want no spill", c, note, err)
	}
	// The quality gate: each of these queues for caldera rather than
	// overflowing onto the lesser model.
	unsuitable := map[string]func(*core.Task){
		"chat":        func(t *core.Task) { t.Spec.Chat = true },
		"uncertain":   func(t *core.Task) { t.Spec.Uncertain = true },
		"needs send":  func(t *core.Task) { t.Spec.NeedsSend = true },
		"failed":      func(t *core.Task) { t.Spec.Failed = core.TierSmall },
		"large brief": func(t *core.Task) { t.Spec.Brief = strings.Repeat("word ", 8000) },
		"wide scope":  func(t *core.Task) { t.Spec.Scope = make([]string, 9) },
		"uncheckable": func(t *core.Task) { t.Spec.ParentID, t.Spec.Output, t.Spec.Playbook = "", "report", "none" },
		"review":      func(t *core.Task) { t.Spec.Playbook = "review" },
		"code writing": func(t *core.Task) {
			t.Spec.Playbook, t.Spec.Output = "swarm-slice", "out"
		},
		"counting rows": func(t *core.Task) {
			t.Spec.Brief = "count errors per service\n" + strings.Repeat("log line\n", 30)
		},
		"money math": func(t *core.Task) {
			t.Spec.Playbook, t.Spec.Brief = "none", "calculate the total with 8% tax and 15% discount"
		},
	}
	for name, spoil := range unsuitable {
		task := helper()
		spoil(&task)
		c, note, err := r.ChooseSpill(task, core.TierHelpers, nil, true, fullCaldera)
		if err != nil || c.Model != "caldera" || !strings.Contains(note, "not spilled:") {
			t.Fatalf("%s = %+v note %q, %v; want queue on caldera with gate reason", name, c, note, err)
		}
	}
	// Orchestrator-tier work never spills, however small; small may.
	// The old name "worker" folds to orchestrator and never spills either.
	for _, tier := range []string{"worker", core.TierOrchestrator, core.TierDeep} {
		if ok, _ := spillSuitable(helper(), tier); ok {
			t.Fatalf("%s must queue, not spill", tier)
		}
	}
	if ok, _ := spillSuitable(helper(), core.TierSmall); !ok {
		t.Fatal("a small checkable small-tier helper should be spill-suitable")
	}
}

// model_slots is additive config: an old file without it loads as no
// per-model caps, and a new one round-trips.
func TestModelSlotsConfigRoundTrip(t *testing.T) {
	var old Provider
	if err := json.Unmarshal([]byte(`{"id":"box","name":"box","kind":"local","owner":"ada","slots":8}`), &old); err != nil {
		t.Fatal(err)
	}
	if old.ModelSlots != nil {
		t.Fatalf("old config gained model slots: %v", old.ModelSlots)
	}
	b, err := json.Marshal(Provider{ID: "box", Slots: 16, ModelSlots: map[string]int{"caldera": 8, "nine": 8}})
	if err != nil {
		t.Fatal(err)
	}
	var back Provider
	if err := json.Unmarshal(b, &back); err != nil || back.ModelSlots["caldera"] != 8 || back.Slots != 16 {
		t.Fatalf("round trip = %+v, %v", back, err)
	}
}

// The mixed wave: 8 small-suitable helpers and 8 hard ones, caps 8/8.
// Suitable work small-firsts onto nine, hard work takes caldera, all
// 16 run at once. Twelve hard helpers alone admit 8 on caldera and
// queue 4 — none overflow onto nine.
func TestCapabilitySplitWave(t *testing.T) {
	srv := modelServer(t, nil)
	cfg := twoModels(srv.URL)
	cfg.Providers[0].Slots = 16
	cfg.Providers[0].ModelSlots = map[string]int{"caldera": 8, "nine": 8}
	cfg.Chains["ada"][core.TierHelpers].Steps[0].Context = 65536
	cfg.Chains["ada"][core.TierHelpers].Steps[1].Context = 16384
	cfg.Chains["ada"][core.TierHelpers].Steps[1].Effort = "off"
	r := open(t, cfg)

	admit := func(tasks []core.Task) (split map[string]int, queued int) {
		split = map[string]int{}
		used := map[string]int{}
		full := func(_, model string) bool { return used[model] >= 8 }
		for _, task := range tasks {
			c, _, err := r.ChooseSpill(task, core.TierHelpers, nil, true, full)
			if err != nil {
				t.Fatal(err)
			}
			if full(c.Provider, c.Model) {
				queued++
				continue
			}
			used[c.Model]++
			split[c.Model]++
		}
		return split, queued
	}
	mk := func(playbook string) core.Task {
		task := localTask()
		task.Spec.ParentID, task.Spec.Output, task.Spec.Playbook = "t_parent", core.ReadOnly, playbook
		return task
	}
	var mixed []core.Task
	for range 8 {
		mixed = append(mixed, mk("extraction"))
	}
	for range 8 {
		mixed = append(mixed, mk("review"))
	}
	split, queued := admit(mixed)
	if split["nine"] != 8 || split["caldera"] != 8 || queued != 0 {
		t.Fatalf("mixed wave split %v queued %d, want nine 8 / caldera 8 / queued 0", split, queued)
	}
	var hard []core.Task
	for range 12 {
		hard = append(hard, mk("review"))
	}
	split, queued = admit(hard)
	if split["caldera"] != 8 || split["nine"] != 0 || queued != 4 {
		t.Fatalf("hard wave split %v queued %d, want caldera 8 / nine 0 / queued 4", split, queued)
	}
}
