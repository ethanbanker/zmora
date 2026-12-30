package model

import (
	"encoding/json"
	"strings"
	"testing"

	"zmora/internal/core"
)

// Saturation spill (Dec 30 gap 3): one provider, two models, per-model
// caps. When the first model is full a suitable queued task starts on
// its sibling instead of queueing beside idle hardware; spill never
// crosses providers (that would change billing), never overrides an
// ask/stop chain, never moves a locked task, and never silently drops
// quality: work the lesser model cannot plainly carry queues instead
// (spillSuitable).
func TestChooseSpill(t *testing.T) {
	srv := modelServer(t, nil)
	cfg := twoModels(srv.URL)
	cfg.Providers[0].Slots = 16
	cfg.Providers[0].ModelSlots = map[string]int{"caldera": 8, "nine": 8}
	r := open(t, cfg)
	fullCaldera := func(provider, model string) bool { return provider == "box" && model == "caldera" }
	helper := func() core.Task {
		t := localTask()
		t.Spec.ParentID = "t_parent"
		t.Spec.Output = core.ReadOnly
		return t
	}

	c, spilled, err := r.ChooseSpill(helper(), core.TierLocal, nil, fullCaldera)
	if err != nil || c.Provider != "box" || c.Model != "nine" || spilled != "caldera" {
		t.Fatalf("spill = %+v from %q, %v; want box/nine from caldera", c, spilled, err)
	}
	// Nothing full: the first model, no spill.
	c, spilled, err = r.ChooseSpill(helper(), core.TierLocal, nil, func(string, string) bool { return false })
	if err != nil || c.Model != "caldera" || spilled != "" {
		t.Fatalf("no-full = %+v from %q, %v", c, spilled, err)
	}
	// Both box models full: no spill to the spare provider.
	c, spilled, err = r.ChooseSpill(helper(), core.TierLocal, nil,
		func(provider, model string) bool { return provider == "box" })
	if err != nil || c.Model != "caldera" || spilled != "" {
		t.Fatalf("both-full = %+v from %q, %v; want queue on caldera", c, spilled, err)
	}
	// Seat affinity: the spilled model can be picked directly.
	if c, ok := r.PickModel(localTask(), core.TierLocal, "box", "nine", nil); !ok || c.Model != "nine" {
		t.Fatalf("PickModel nine = %+v, %v", c, ok)
	}
	if cap, ok := r.ModelCap("box", "caldera"); !ok || cap != 8 {
		t.Fatalf("ModelCap caldera = %d, %v", cap, ok)
	}
	// An ask-on-fallback chain does not spill.
	cfg.Chains["ada"][core.TierLocal] = Chain{OnFallback: Ask,
		Steps: cfg.Chains["ada"][core.TierLocal].Steps}
	r2 := open(t, cfg)
	c, spilled, err = r2.ChooseSpill(helper(), core.TierLocal, nil, fullCaldera)
	if err != nil || c.Model != "caldera" || spilled != "" {
		t.Fatalf("ask chain = %+v from %q, %v; want no spill", c, spilled, err)
	}
	// A locked task does not spill.
	locked := helper()
	locked.Spec.LockedProvider, locked.Spec.LockedModel = "box", "caldera"
	c, spilled, err = r.ChooseSpill(locked, core.TierLocal, nil, fullCaldera)
	if err != nil || c.Model != "caldera" || spilled != "" {
		t.Fatalf("locked = %+v from %q, %v; want no spill", c, spilled, err)
	}
	// The quality gate: each of these queues for caldera rather than
	// overflowing onto the lesser model.
	unsuitable := map[string]func(*core.Task){
		"chat":        func(t *core.Task) { t.Spec.Chat = true },
		"uncertain":   func(t *core.Task) { t.Spec.Uncertain = true },
		"needs send":  func(t *core.Task) { t.Spec.NeedsSend = true },
		"failed":      func(t *core.Task) { t.Spec.Failed = core.TierLight },
		"large brief": func(t *core.Task) { t.Spec.Brief = strings.Repeat("x", 7000) },
		"wide scope":  func(t *core.Task) { t.Spec.Scope = make([]string, 9) },
		"uncheckable": func(t *core.Task) { t.Spec.ParentID, t.Spec.Output = "", "report" },
	}
	for name, spoil := range unsuitable {
		task := helper()
		spoil(&task)
		c, spilled, err := r.ChooseSpill(task, core.TierLocal, nil, fullCaldera)
		if err != nil || c.Model != "caldera" || spilled != "" {
			t.Fatalf("%s = %+v from %q, %v; want queue on caldera", name, c, spilled, err)
		}
	}
	// Worker-tier work never spills, however small; light may.
	if spillSuitable(helper(), core.TierWorker) || spillSuitable(helper(), core.TierOrchestrator) || spillSuitable(helper(), core.TierDeep) {
		t.Fatal("worker/orchestrator/deep must queue, not spill")
	}
	if !spillSuitable(helper(), core.TierLight) {
		t.Fatal("a small checkable light helper should be spill-suitable")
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
