package model

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"zmora/internal/core"
)

// The dollars in a brief hold before a call is made, not after it was charged.
func TestACallThatCouldCostMoreThanTheTaskHasIsNotMade(t *testing.T) {
	c := config()
	c.DailyUSD["ada"] = 1000
	c.Chains["ada"][core.TierOrchestrator] = Chain{OnFallback: Tell, Steps: []Step{{Provider: "api", Model: "big", PriceIn: f(1), PriceOut: f(10), MaxTokens: 100_000}}}
	r := open(t, c)
	r.of("api").signedIn = true
	none := func(string, string, string) (float64, error) { return 0, nil }
	task := core.Task{Profile: "ada", Tier: core.TierOrchestrator, Spec: core.Spec{Goal: "g", Brief: "b", Budget: core.Budget{MaxCostUSD: 5}}}

	ch, err := r.Choose(task, core.TierOrchestrator, none)
	if err != nil || ch.Plan.MaxTokens != 100_000 {
		t.Fatalf("enough money: %+v %v", ch, err)
	}
	// Less money, a shorter answer, still within it.
	task.Spec.Budget.MaxCostUSD = 0.5
	ch, err = r.Choose(task, core.TierOrchestrator, none)
	if err != nil || ch.Plan.MaxTokens >= 100_000 || ch.Plan.MaxTokens < MinTokens || ch.Plan.ReservedUSD > 0.5 {
		t.Fatalf("half a dollar: %+v %v", ch, err)
	}
	// What the task and its helpers spent, metered, is gone. List-price
	// cost of free or subscription work does not count against it.
	task.Usage.CostUSD, task.ChildCost = 0.3, 0.19
	task.MeteredUSD, task.ChildMeteredUSD = 0.3, 0.19
	var no *Unavailable
	if ch, err = r.Choose(task, core.TierOrchestrator, none); !errors.As(err, &no) || !no.OverTask || no.Hold || no.OverBudget {
		t.Fatalf("one cent left: %+v %v", ch, err)
	}
	if !strings.Contains(no.Why, "the task's own budget of $0.5000: $0.4900 is spent") {
		t.Fatal(no.Why)
	}
}

// A guess is most likely from a small model left at its server's own temperature.
func TestALocalModelNeverRunsWithoutItsTemperature(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		b, _ := io.ReadAll(r.Body)
		if strings.Contains(string(b), "temperature") {
			w.WriteHeader(400)
			io.WriteString(w, `{"error":"temperature is not supported"}`)
			return
		}
		io.WriteString(w, `data: {"model":"m","choices":[{"finish_reason":"tool_calls","delta":{"tool_calls":[{"index":0,"function":{"name":"shell","arguments":"{\"command\":\"ls\"}"}}]}}]}`+"\n\n")
	}))
	defer srv.Close()
	c := config()
	c.Providers[4].URL = srv.URL
	r := open(t, c)
	task := core.Task{Profile: "ada", Tier: core.TierHelpers, Spec: core.Spec{Goal: "g", Brief: "b", Capabilities: []string{"work"}}}
	ch, err := r.Choose(task, core.TierHelpers, nil)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		_, err = r.Call(context.Background(), task, core.ModelRequested{Tier: core.TierHelpers, Model: ch.Model, Plan: ch.Plan})
		if err == nil || !strings.Contains(err.Error(), "refuses the temperature setting") {
			t.Fatalf("it ran without the temperature, or did not say why not: %v", err)
		}
	}
	if calls != 2 {
		t.Fatalf("%d calls, want one for each request", calls)
	}
}
