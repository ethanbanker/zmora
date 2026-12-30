package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"zmora/internal/core"
	"zmora/internal/fake"
	"zmora/internal/model"
)

// #3 + #7: twelve helpers from a $0.50 parent whose list-price cost is way
// over budget: none refused on budget, each gets at least the floor, eight
// start and four queue visibly.
func TestDelegateQueuesAndFloorsChildBudget(t *testing.T) {
	e, _ := fullEngine(t)
	parent := core.Task{ID: "t_parent", Profile: "ada", Tier: core.TierOrchestrator,
		Spec: core.Spec{Goal: "g", Brief: "b", Scope: []string{"."}, Output: core.ReadOnly,
			Capabilities: []string{"read", "work"}, Budget: core.Budget{MaxCostUSD: 0.50}}}
	parent.Usage.CostUSD = 10 // list price only; nothing metered spent
	var briefs []string
	for i := 0; i < 12; i++ {
		briefs = append(briefs, fmt.Sprintf(
			`{"goal":"probe %d","brief":"look","tier":"local","scope":["."],"output":"read-only","verification":"$ true"}`, i))
	}
	input := json.RawMessage(`{"tasks":[` + strings.Join(briefs, ",") + `]}`)
	var delegated *core.Delegated
	emit := func(typ string, p any) error {
		if d, ok := p.(core.Delegated); ok {
			delegated = &d
		}
		if g, ok := p.(core.GateRefused); ok {
			t.Logf("gate refused: %v", g.Reasons)
		}
		return nil
	}
	if err := e.delegate(parent, core.Delegate{Step: 1, Input: input}, emit); err != nil {
		t.Fatal(err)
	}
	if delegated == nil || len(delegated.Children) != 12 {
		t.Fatalf("delegated %+v", delegated)
	}
	queued := 0
	for i, c := range delegated.Children {
		if c.ID == "" {
			t.Fatalf("child %d refused: %v", i, c.Refused)
		}
		if c.Queued {
			queued++
			if !strings.Contains(c.Note, "queued") {
				t.Errorf("queued child %d note %q", i, c.Note)
			}
		}
		kid, ok := e.Task(c.ID)
		if !ok {
			t.Fatalf("child %d not created", i)
		}
		if kid.Spec.Budget.MaxCostUSD < core.MinChildCostUSD {
			t.Errorf("child %d budget $%.4f under floor $%.2f", i, kid.Spec.Budget.MaxCostUSD, core.MinChildCostUSD)
		}
	}
	if queued != 4 {
		t.Errorf("%d queued, want 4 of 12 at concurrency 8", queued)
	}
	// results() carries metered spend separately from list price.
	kid, _ := e.Task(delegated.Children[0].ID)
	kid.MeteredUSD = 0.03
	e.mu.Lock()
	e.tasks[kid.ID] = kid
	e.mu.Unlock()
	if r := e.results(delegated.Children[:1]); len(r) != 1 || r[0].MeteredUSD != 0.03 {
		t.Errorf("results metered: %+v", r)
	}
}

// #10: a transiently blocked task retries by itself when stale, expires
// when its retries are used up, and a person-block is never touched.
func TestSweepStaleBlocked(t *testing.T) {
	e, _ := fullEngine(t)
	mk := func(id, reason string) {
		if err := e.commit(core.EvTaskCreated, "ada", id, core.Spec{Goal: "g", Brief: "b"}); err != nil {
			t.Fatal(err)
		}
		if err := e.commit(core.EvTaskDispatched, "ada", id, core.Dispatched{Tier: core.TierOrchestrator}); err != nil {
			t.Fatal(err)
		}
		if err := e.commit(core.EvTaskBlocked, "ada", id, core.Blocked{Reason: reason, Detail: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	mk("t_model", core.ReasonModel)
	mk("t_gate", core.ReasonGate)
	mk("t_old", core.ReasonModel)
	e.mu.Lock()
	old := e.tasks["t_old"]
	old.StaleRetries = core.MaxStaleRetries
	e.tasks["t_old"] = old
	e.mu.Unlock()

	if n := e.sweepStaleBlocked(context.Background(), time.Now().Add(31*time.Minute)); n != 1 {
		t.Fatalf("swept %d at 31m, want the one transient block", n)
	}
	if t1, _ := e.Task("t_model"); t1.State == core.StateBlocked {
		t.Errorf("stale model block not retried: %+v", t1.State)
	}
	if t2, _ := e.Task("t_gate"); t2.State != core.StateBlocked {
		t.Errorf("person block was touched: %v", t2.State)
	}
	if n := e.sweepStaleBlocked(context.Background(), time.Now().Add(25*time.Hour)); n != 1 {
		t.Fatalf("swept %d at 25h, want the exhausted one expired", n)
	}
	if t3, _ := e.Task("t_old"); t3.State != core.StateFailed {
		t.Errorf("exhausted stale block state %v, want failed", t3.State)
	}
	// The board note says what happens next for a transient block.
	mk("t_note", core.ReasonHand)
	note, _ := e.Task("t_note")
	if got := staleNote(note); !strings.Contains(got, "retries by itself") {
		t.Errorf("stale note %q", got)
	}
	if e.needsPerson(note) {
		t.Error("transient block counted as needing a person")
	}
}

// #11: the same schedule window runs once, however often it is asked for.
func TestScheduleWindowRunsOnce(t *testing.T) {
	e, _ := fullEngine(t)
	id, err := e.SaveSchedule("ada", core.Schedule{Name: "nightly", Cron: "0 3 * * *",
		Kind: core.RunsHeartbeat, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	due := time.Date(2026, 12, 29, 3, 0, 0, 0, time.UTC)
	for i := 0; i < 3; i++ {
		var s core.Schedule
		for _, x := range e.Schedules("ada") {
			if x.ID == id {
				s = x
			}
		}
		// Later the same window, as a restart or RunNow would ask.
		if err := e.runSchedule(s, due.Add(time.Duration(i)*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	evs, err := e.store.OfType(core.EvHeartbeat)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 1 {
		t.Fatalf("heartbeat ran %d times in one window", len(evs))
	}
	var s core.Schedule
	for _, x := range e.Schedules("ada") {
		if x.ID == id {
			s = x
		}
	}
	if s.LastKey != core.RunKey(id, due.Format(time.RFC3339)) {
		t.Errorf("LastKey %q", s.LastKey)
	}
	if !strings.Contains(s.LastOutcome, "already ran") {
		t.Errorf("repeat not recorded as skipped: %q", s.LastOutcome)
	}
	// The next window runs again.
	if err := e.runSchedule(s, due.Add(24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if evs, _ := e.store.OfType(core.EvHeartbeat); len(evs) != 2 {
		t.Fatalf("next window did not run: %d heartbeats", len(evs))
	}
}

type restRecorder struct {
	fake.Model
	rests      []string
	modelRests []string
}

func (r *restRecorder) Rest(provider string, _ time.Time, _ string) {
	r.rests = append(r.rests, provider)
}
func (r *restRecorder) RestModel(provider, model string, _ time.Time, _ string) {
	r.modelRests = append(r.modelRests, provider+"/"+model)
}

// A rest recorded for one model is restored as that model's, not widened to
// the whole provider.
func TestRestoreModelOnlyRest(t *testing.T) {
	e, _ := fullEngine(t)
	if err := e.cfg.Settings.Update(func(c *model.Config) error {
		c.Providers, c.Chains = nil, nil
		return nil
	}, nil); err != nil {
		t.Fatal(err)
	}
	until := time.Now().Add(time.Hour)
	for _, p := range []model.Problem{
		{Provider: "p1", Model: "m1", Until: until, Why: "rate limited"},
		{Provider: "p2", Until: until, Why: "down"},
	} {
		if err := e.commit(core.EvLoginRested, "ada", "", p); err != nil {
			t.Fatal(err)
		}
	}
	rec := &restRecorder{}
	e.model = rec
	if err := e.restoreProviders(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(rec.modelRests) != 1 || rec.modelRests[0] != "p1/m1" {
		t.Errorf("model rests restored: %v", rec.modelRests)
	}
	if len(rec.rests) != 1 || rec.rests[0] != "p2" {
		t.Errorf("provider rests restored: %v", rec.rests)
	}
}

// #8: timeline steps separate list price from metered spend.
func TestTimelineMeteredVsList(t *testing.T) {
	step := func(billing string, cost float64) []core.Event {
		req, _ := json.Marshal(core.ModelRequested{Step: 1, Tier: core.TierOrchestrator,
			Model: "m", Plan: core.Plan{Provider: "p", Billing: billing}})
		resp, _ := json.Marshal(core.ModelResponded{Step: 1, Model: "m",
			Action: core.Action{Kind: core.ActTool, Tool: "shell"},
			Usage:  core.Usage{CostUSD: cost}})
		return []core.Event{
			{Type: core.EvModelRequested, Payload: req},
			{Type: core.EvModelResponded, Payload: resp},
		}
	}
	sub := routeOf(step(core.BillingSubscription, 0.50))
	if len(sub) != 1 || sub[0].CostUSD != 0.50 || sub[0].MeteredUSD != 0 {
		t.Errorf("subscription step: %+v", sub)
	}
	met := routeOf(step(core.BillingMetered, 0.50))
	if len(met) != 1 || met[0].CostUSD != 0.50 || met[0].MeteredUSD != 0.50 {
		t.Errorf("metered step: %+v", met)
	}
}
