package daemon

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"zmora/internal/core"
	"zmora/internal/model"
)

// Slots visibility: helpers rule 8, provider slots 4 — platform and
// host_status say admitted vs queued with wait durations and name the
// mismatch plainly. The configured slots value is surfaced, not changed.
func TestSlotsVisibilityPlatformAndHost(t *testing.T) {
	e, _ := fullEngine(t)
	err := e.cfg.Settings.Update(func(c *model.Config) error {
		c.Providers = append(c.Providers, model.Provider{ID: "steam", Name: "Steam-Engine",
			Kind: "local", Owner: "ada", URL: "http://127.0.0.1:8080", Slots: 4})
		if c.Chains["ada"] == nil {
			c.Chains["ada"] = map[string]model.Chain{}
		}
		c.Chains["ada"][core.TierHelpers] = model.Chain{OnFallback: model.Tell,
			Steps: []model.Step{{Provider: "steam", Model: "qwen4-caldera"}}}
		return nil
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	e.busy["steam"] = 4
	e.mu.Unlock()
	if err := e.commit(core.EvTaskCreated, "ada", "waiting1", core.Spec{Goal: "probe", Brief: "b"}); err != nil {
		t.Fatal(err)
	}
	// Dispatch it onto local so its chain's first step is steam, then hold it.
	if err := e.commit(core.EvTaskDispatched, "ada", "waiting1", core.Dispatched{Tier: core.TierHelpers}); err != nil {
		t.Fatal(err)
	}
	if err := e.commit(core.EvTaskHeld, "ada", "waiting1",
		core.Held{Why: "waiting for a free model slot: 4 of 4 in use"}); err != nil {
		t.Fatal(err)
	}

	out := e.platformState(context.Background(), "ada", nil)
	if out["helpers_concurrent_rule"] != 8 {
		t.Fatalf("helpers_concurrent_rule %v, want 8", out["helpers_concurrent_rule"])
	}
	b, _ := json.Marshal(out["slots"])
	var slots []providerSlots
	if err := json.Unmarshal(b, &slots); err != nil {
		t.Fatal(err)
	}
	var steam *providerSlots
	for i := range slots {
		if slots[i].Provider == "steam" {
			steam = &slots[i]
		}
	}
	if steam == nil || steam.Slots != 4 || steam.Admitted != 4 || steam.Queued != 1 ||
		len(steam.Waiting) != 1 || steam.Waiting[0].Task != "waiting1" {
		t.Fatalf("steam slots %+v (all %+v)", steam, slots)
	}
	if !strings.Contains(steam.Note, "helpers allow 8 at once, provider slots 4") {
		t.Fatalf("mismatch note %q", steam.Note)
	}
	// Configured value untouched.
	if p, _ := e.cfg.Settings.Config().Provider("steam"); p.Slots != 4 {
		t.Fatalf("slots config changed to %d", p.Slots)
	}
	text, _ := e.hostStatus(context.Background(), "ada")
	for _, want := range []string{"helpers: up to 8 at once", "slots Steam-Engine: 4 admitted of 4, 1 queued",
		"helpers allow 8 at once, provider slots 4"} {
		if !strings.Contains(text, want) {
			t.Errorf("host_status lacks %q:\n%s", want, text)
		}
	}
	// Timeline carries the same slots picture.
	task, _ := e.Task("waiting1")
	tl, err := e.timelineOf(task)
	if err != nil || tl["helpers_concurrent_rule"] != 8 || tl["slots"] == nil {
		t.Fatalf("timeline slots: %v %v", tl["helpers_concurrent_rule"], err)
	}
}

// Timeline blind spots: delegate queueing/refusal and gate refusals appear
// in the timeline (not only prose), and a no-cost model step explains itself.
func TestTimelineDelegateAndNoCost(t *testing.T) {
	evs := logOf(
		core.EvTaskDelegated, core.Delegated{Step: 1, Children: []core.Child{
			{ID: "c1", Goal: "probe one"},
			{ID: "c2", Goal: "probe two", Queued: true, Note: "8 helpers start now and 4 are queued (8 at a time)"},
			{Goal: "probe three", Refused: []string{"scope: x is outside your own scope"}},
		}},
		core.EvGateRefused, core.GateRefused{Step: 2, Reasons: []string{"brief 1: children: 32 live helpers is the most"}},
		core.EvModelRequested, core.ModelRequested{Step: 3, Tier: core.TierHelpers, Model: "qwen",
			Plan: core.Plan{Provider: "steam", Billing: "free"}},
		core.EvModelResponded, core.ModelResponded{Step: 3, Model: "qwen",
			Action: core.Action{Kind: core.ActComplete, Summary: "done"}, Usage: core.Usage{TokensIn: 10}},
		core.EvModelRequested, core.ModelRequested{Step: 4, Tier: core.TierOrchestrator, Model: "sonnet",
			Plan: core.Plan{Provider: "claude", Billing: "subscription"}},
		core.EvModelResponded, core.ModelResponded{Step: 4, Model: "sonnet",
			Action: core.Action{Kind: core.ActComplete, Summary: "done"}, Usage: core.Usage{TokensIn: 10}},
	)
	steps := routeOf(evs)
	var all strings.Builder
	for _, s := range steps {
		all.WriteString(s.Kind + " " + s.Detail + "\n")
	}
	for _, want := range []string{"queued: 8 helpers start now", "refused: scope: x is outside",
		"refused brief 1: children:", "no cost: a free (local) route",
		"no metered cost: a subscription route"} {
		if !strings.Contains(all.String(), want) {
			t.Errorf("timeline lacks %q:\n%s", want, all.String())
		}
	}
}

// A full-seat Ask that does not need to send is not forced send-capable:
// its spec keeps inherited caps for helpers but routing can go local, and
// max_usd is recorded as an explicit cap.
func TestFullSeatAskDoesNotForceSend(t *testing.T) {
	e, _ := fullEngine(t)
	// Make ada an owner so the full seat gets owner caps.
	if err := e.cfg.Settings.Update(func(c *model.Config) error {
		c.People[0].Owner = true
		return nil
	}, nil); err != nil {
		t.Fatal(err)
	}
	full := APIKey{ID: "a", Person: "ada", Name: "muse", Agent: &Rights{Full: true, TaskUSD: 5, DayUSD: 25}}
	id, err := e.AskByKey(full, Ask{Request: "count the lines", Check: "$ wc -l a.txt", MaxUSD: 0.001})
	if err != nil {
		t.Fatal(err)
	}
	task, _ := e.Task(id)
	if task.Spec.NeedsSend {
		t.Fatal("full-seat ask forced NeedsSend")
	}
	if !task.Spec.CapsInherited {
		t.Fatal("full-seat caps not marked inherited")
	}
	if !task.Spec.Budget.ExplicitCost || task.Spec.Budget.MaxCostUSD != 0.001 {
		t.Fatalf("max_usd not explicit: %+v", task.Spec.Budget)
	}
	if tier, why := core.Route(task.Spec); tier == core.TierOrchestrator && strings.Contains(why, "send") {
		t.Fatalf("routed to worker for sending it never asked for: %s %s", tier, why)
	}
}
