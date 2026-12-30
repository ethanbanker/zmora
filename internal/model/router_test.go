package model

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"zmora/internal/core"
)

// twoModels is one server with two models on it and a spare server behind
// them: the shape where resting the provider for one model's failure used
// to skip its sibling too.
func twoModels(url string) Config {
	step := func(provider, model string) Step {
		return Step{Provider: provider, Model: model, Temperature: f(0.1)}
	}
	return Config{
		People: []Person{{Name: "ada", Owner: true}},
		Providers: []Provider{
			{ID: "box", Name: "box", Kind: "local", Owner: "ada", URL: url, Slots: 4},
			{ID: "spare", Name: "spare", Kind: "local", Owner: "ada", URL: url, Slots: 1},
		},
		Chains: map[string]map[string]Chain{"ada": {core.TierHelpers: {OnFallback: Tell,
			Steps: []Step{step("box", "caldera"), step("box", "nine"), step("spare", "haiku")}}}},
		DailyUSD: map[string]float64{},
	}.fill()
}

// modelServer answers per model name: a status in fail, else a finished
// tool call with usage reported.
func modelServer(t *testing.T, fail map[string]int) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var body struct{ Model string }
		json.NewDecoder(req.Body).Decode(&body)
		if status := fail[body.Model]; status != 0 {
			w.WriteHeader(status)
			io.WriteString(w, `{"error":"no such model"}`)
			return
		}
		io.WriteString(w, `data: {"model":"`+body.Model+`","choices":[{"finish_reason":"tool_calls","delta":{"tool_calls":[{"index":0,"function":{"name":"complete","arguments":"{\"summary\":\"done\",\"evidence\":{}}"}}]}}],"usage":{"prompt_tokens":11,"completion_tokens":7}}`+"\n\n")
	}))
	t.Cleanup(srv.Close)
	return srv
}

func localTask() core.Task {
	return core.Task{Profile: "ada", Tier: core.TierHelpers,
		Spec: core.Spec{Goal: "g", Brief: "b", Lifetime: core.Ephemeral, Capabilities: []string{"work"}}}
}

func choose(t *testing.T, r *Router) Choice {
	t.Helper()
	c, err := r.Choose(localTask(), core.TierHelpers, nil)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func call(t *testing.T, r *Router, c Choice) (Reply, error) {
	t.Helper()
	req := core.ModelRequested{Tier: core.TierHelpers, Model: c.Model, Plan: c.Plan}
	return r.Call(context.Background(), localTask(), req)
}

func TestOneModelRestingLeavesItsSibling(t *testing.T) {
	srv := modelServer(t, map[string]int{"caldera": 404})
	r := open(t, twoModels(srv.URL))
	now := time.Now()
	r.now = func() time.Time { return now }

	c := choose(t, r)
	if c.Provider != "box" || c.Model != "caldera" {
		t.Fatal(c)
	}
	_, err := call(t, r, c)
	var gone *Problem
	if !errors.As(err, &gone) || gone.Provider != "box" || gone.Model != "caldera" {
		t.Fatalf("a 404 for one model rested %+v, err %v", gone, err)
	}
	// The sibling on the same server is next, not the spare behind it.
	if c = choose(t, r); c.Provider != "box" || c.Model != "nine" {
		t.Fatalf("sibling skipped: %+v", c)
	}
	rep, err := call(t, r, c)
	if err != nil || rep.Usage.TokensIn != 11 || rep.Usage.TokensOut != 7 {
		t.Fatalf("%+v %v", rep, err)
	}
	for _, s := range r.Statuses() {
		if s.ID == "box" && (s.State != "ready" || len(s.RestingModels) != 1 || s.RestingModels[0] != "caldera") {
			t.Fatalf("box status %+v", s)
		}
	}
	// A short rest of one model is fallen through, not waited out: waiting
	// is for a provider hiccup, and another step can run now.
	r.RestModel("box", "nine", now.Add(30*time.Second), "busy")
	if c = choose(t, r); c.Provider != "spare" || c.Model != "haiku" {
		t.Fatalf("short model rest not fallen through: %+v", c)
	}
	// But a short rest of the whole spare provider is still waited out.
	r.Rest("spare", now.Add(30*time.Second), "limit")
	_, err = r.Choose(localTask(), core.TierHelpers, nil)
	var no *Unavailable
	if !errors.As(err, &no) || !no.Hold {
		t.Fatalf("provider hiccup not held: %v", err)
	}
	// When the rests pass, the first model is first again.
	now = now.Add(3 * time.Minute)
	if c = choose(t, r); c.Model != "caldera" {
		t.Fatalf("rest did not pass: %+v", c)
	}
}

func TestProviderWideFailuresRestEveryModel(t *testing.T) {
	// The key is refused: that is the account, so both models on the server
	// are skipped, as before.
	srv := modelServer(t, map[string]int{"caldera": 401})
	r := open(t, twoModels(srv.URL))
	_, err := call(t, r, choose(t, r))
	var gone *Problem
	if !errors.As(err, &gone) || !gone.LoggedOut || gone.Model != "" {
		t.Fatalf("%+v %v", gone, err)
	}
	if c := choose(t, r); c.Provider != "spare" {
		t.Fatalf("signed-out provider still used: %+v", c)
	}

	// Nothing listening: reaching the server is the problem, so after the
	// second failure the whole provider rests, both models with it.
	r = open(t, twoModels("http://127.0.0.1:1"))
	c := choose(t, r)
	if _, err = call(t, r, c); err == nil || errors.As(err, &gone) {
		t.Fatalf("first failure should be retried, got %v", err)
	}
	if _, err = call(t, r, c); !errors.As(err, &gone) || gone.Provider != "box" || gone.Model != "" {
		t.Fatalf("unreachable server rested %+v, err %v", gone, err)
	}
	if c = choose(t, r); c.Provider != "spare" {
		t.Fatalf("down provider still used: %+v", c)
	}
}

// Which refusals rest one model and which rest the provider.
func TestBlameRestsAsLittleAsTheRefusalIsAbout(t *testing.T) {
	p := Provider{ID: "box"}
	now := time.Now()
	for _, tc := range []struct {
		status    int
		model     string
		text      string
		wantModel string
		loggedOut bool
	}{
		{401, "caldera", "bad key", "", true},
		{403, "caldera", "forbidden", "", true},
		{402, "caldera", "no credit", "", false},
		{404, "caldera", "no such model", "caldera", false},
		{404, "", "no such path", "", false}, // listing: no model was asked
		{429, "caldera", "slow down", "caldera", false},
		{429, "caldera", "insufficient_quota", "", false},
	} {
		resp := &http.Response{Header: http.Header{}}
		err := blame(p, tc.model, resp, &refusal{tc.status, tc.text}, now)
		var gone *Problem
		if !errors.As(err, &gone) || gone.Model != tc.wantModel || gone.LoggedOut != tc.loggedOut {
			t.Errorf("%d %q: rested %+v, want model %q loggedOut %v", tc.status, tc.text, gone, tc.wantModel, tc.loggedOut)
		}
	}
}

// A server that answers 5xx for one model is up; the model is what failed.
func TestModelFailingRepeatedlyRestsOnlyItself(t *testing.T) {
	srv := modelServer(t, map[string]int{"caldera": 500})
	r := open(t, twoModels(srv.URL))
	c := choose(t, r)
	var gone *Problem
	if _, err := call(t, r, c); err == nil || errors.As(err, &gone) {
		t.Fatalf("first failure should be retried, got %v", err)
	}
	if c = choose(t, r); c.Model != "caldera" {
		t.Fatalf("rested after one failure: %+v", c)
	}
	if _, err := call(t, r, c); !errors.As(err, &gone) || gone.Model != "caldera" {
		t.Fatalf("second failure rested %+v, err %v", gone, err)
	}
	if c = choose(t, r); c.Provider != "box" || c.Model != "nine" {
		t.Fatalf("sibling skipped: %+v", c)
	}
	if _, err := call(t, r, c); err != nil {
		t.Fatal(err)
	}
}

func TestConfigIsCachedUntilItChanges(t *testing.T) {
	r := open(t, config())
	a, b := r.Config(), r.Config()
	if &a.People[0] != &b.People[0] {
		t.Fatal("Config rebuilt instead of serving the cache")
	}
	version := r.version
	if err := r.Update(func(c *Config) error { c.DailyUSD["ada"] = 5; return nil }, nil); err != nil {
		t.Fatal(err)
	}
	c := r.Config()
	if c.DailyUSD["ada"] != 5 || a.DailyUSD["ada"] != 0 {
		t.Fatalf("cache not invalidated, or old snapshot changed: new %v old %v", c.DailyUSD, a.DailyUSD)
	}
	if &c.People[0] == &a.People[0] || r.version == version {
		t.Fatal("snapshot not rebuilt after Update")
	}
	// A refused change changes nothing, cache included.
	version = r.version
	if err := r.Update(func(*Config) error { return errors.New("no") }, nil); err == nil {
		t.Fatal("refused update accepted")
	}
	if d := r.Config(); &d.People[0] != &c.People[0] || r.version != version {
		t.Fatal("cache dropped by a refused update")
	}
	// Readers and a writer at once: run with -race.
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 50 {
				_ = r.Config().People[0].Name
			}
		})
	}
	wg.Go(func() {
		for i := range 50 {
			r.Update(func(c *Config) error { c.DailyUSD["ada"] = float64(i); return nil }, nil)
		}
	})
	wg.Wait()
}

// Token counts reach the recorded usage even when the server reports none,
// so a budget looking at usage sees the call.
func TestUsageCountedWhenServerReportsNone(t *testing.T) {
	piece := `data: {"choices":[{"delta":{"content":"x"}}]}` + "\n\n"
	done := `data: {"choices":[{"finish_reason":"stop","delta":{}}]}` + "\n\n"

	out, err := readStream(strings.NewReader(piece+piece+done), false)
	if err != nil || out.usage.TokensOut != 3 {
		t.Fatalf("no usage reported: %+v %v", out.usage, err)
	}
	// A prompt count with no tokens out yet is kept, and what arrived is
	// counted for the rest.
	usage := `data: {"choices":[],"usage":{"prompt_tokens":42,"completion_tokens":0}}` + "\n\n"
	out, err = readStream(strings.NewReader(piece+usage+done), false)
	if err != nil || out.usage.TokensIn != 42 || out.usage.TokensOut != 2 {
		t.Fatalf("prompt-only usage: %+v %v", out.usage, err)
	}
	// Reported usage wins over counting.
	usage = `data: {"choices":[],"usage":{"prompt_tokens":42,"completion_tokens":9}}` + "\n\n"
	out, err = readStream(strings.NewReader(piece+usage+done), false)
	if err != nil || out.usage.TokensIn != 42 || out.usage.TokensOut != 9 {
		t.Fatalf("reported usage: %+v %v", out.usage, err)
	}
	// Cache counts are kept with the rest, under either name servers use.
	usage = `data: {"choices":[],"usage":{"prompt_tokens":42,"completion_tokens":9,"cache_creation_input_tokens":30,"prompt_tokens_details":{"cached_tokens":10}}}` + "\n\n"
	out, err = readStream(strings.NewReader(piece+usage+done), false)
	if err != nil || out.usage.CacheRead != 10 || out.usage.CacheWrite != 30 {
		t.Fatalf("cache usage: %+v %v", out.usage, err)
	}
	// A reply that breaks off keeps its count, and rests only its model.
	out, err = readStream(strings.NewReader(piece+piece), false)
	var away *unreachable
	if !errors.As(err, &away) || !away.onlyModel || out.usage.TokensOut != 2 {
		t.Fatalf("broke off: %+v %v", out.usage, err)
	}
}

// The dollar budget counts metered spend only. List-price cost recorded for
// free and subscription calls must not block a metered call, and metered
// spend must, through core's pre-flight.
func TestMeteredPlanCountsMeteredSpendOnly(t *testing.T) {
	c := Config{
		People:    []Person{{Name: "ada", Owner: true}},
		Providers: []Provider{{ID: "api", Name: "api", Kind: "openai", Owner: "ada", Slots: 1}},
		Chains: map[string]map[string]Chain{"ada": {core.TierOrchestrator: {OnFallback: Tell,
			Steps: []Step{{Provider: "api", Model: "big", PriceIn: f(1), PriceOut: f(10)}}}}},
		DailyUSD: map[string]float64{"ada": 100},
	}.fill()
	r := open(t, c)
	r.of("api").checked, r.of("api").signedIn = time.Now(), true
	spent := func(string, string, string) (float64, error) { return 0, nil }
	task := core.Task{Profile: "ada", Spec: core.Spec{Lifetime: core.Ephemeral,
		Budget: core.Budget{MaxCostUSD: 1}}}
	// Nearly the whole budget in list-price cost, none of it metered.
	task.Usage.CostUSD, task.ChildCost = 0.99, 0.5
	ch, err := r.Choose(task, core.TierOrchestrator, spent)
	if err != nil || ch.Plan.Billing != Metered || ch.Plan.ReservedUSD <= 0 {
		t.Fatalf("list-price cost blocked a metered call: %+v %v", ch, err)
	}
	// Metered spend near the cap: a shorter answer is planned to fit.
	// Left is $0.06: the prompt's own reserve grew with the skill
	// guidance, and at $0.05 left the fitted answer fell under
	// MinTokens, so no shrink was possible at all.
	task.MeteredUSD, task.ChildMeteredUSD = 0.89, 0.05
	ch, err = r.Choose(task, core.TierOrchestrator, spent)
	if err != nil || ch.Plan.MaxTokens >= DefaultTokens || ch.Plan.MaxTokens < MinTokens ||
		ch.Plan.ReservedUSD > 0.06+1e-9 {
		t.Fatalf("answer not shrunk to fit what is left: %+v %v", ch.Plan, err)
	}
	// Metered spend at the cap: refused before the call, as the task's own
	// budget, so Choose reports it that way.
	task.MeteredUSD = 0.999
	_, err = r.Choose(task, core.TierOrchestrator, spent)
	var no *Unavailable
	if !errors.As(err, &no) || !no.OverTask || !strings.Contains(no.Why, taskMoney) {
		t.Fatalf("metered spend did not block: %v", err)
	}
}

// The Claude Code budget cap is what is left of the metered budget, not
// what is left after list-price cost.
func TestClaudeBudgetCapCountsMeteredSpendOnly(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "claude")
	os.WriteFile(bin, []byte("#!/bin/sh\nprintf '%s\\0' \"$@\" > "+dir+"/args\ncat >/dev/null\necho '{\"type\":\"result\",\"structured_output\":{\"kind\":\"blocked\",\"reason\":\"x\"}}'\n"), 0o755)
	task := core.Task{Profile: "ada", Spec: core.Spec{Goal: "g", Brief: "b",
		Budget: core.Budget{MaxCostUSD: 2}}}
	task.Usage.CostUSD, task.ChildCost = 1.9, 0.5
	task.MeteredUSD, task.ChildMeteredUSD = 0.25, 0.25
	req := core.ModelRequested{Tier: core.TierOrchestrator, Model: "sonnet", Plan: core.Plan{Provider: "a1", Billing: Subscription}}
	if _, err := callClaude(context.Background(), bin, Provider{ID: "a1", LoginDir: dir}, task, req, time.Now()); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(dir + "/args")
	args := strings.Split(strings.TrimSuffix(string(b), "\x00"), "\x00")
	i := slices.Index(args, "--max-budget-usd")
	if i < 0 || args[i+1] != "1.5000" {
		t.Fatalf("budget cap in %v, want 1.5000", args)
	}
}

// Failure classification beyond blame's table: 529 rests the provider,
// quota says quota, a Retry-After in the past still rests briefly, and
// free() is what decides a failed call certainly cost nothing.
func TestFailureClassification(t *testing.T) {
	p := Provider{ID: "box"}
	now := time.Now()
	resp := &http.Response{Header: http.Header{}}
	var gone *Problem
	if err := blame(p, "m", resp, &refusal{529, "overloaded"}, now); !errors.As(err, &gone) ||
		gone.Model != "" || gone.LoggedOut || !gone.Until.After(now) {
		t.Fatalf("529: %+v %v", gone, err)
	}
	if err := blame(p, "m", resp, &refusal{429, "insufficient_quota"}, now); !errors.As(err, &gone) ||
		!strings.Contains(gone.Why, "quota") {
		t.Fatalf("quota: %+v %v", gone, err)
	}
	past := &http.Response{Header: http.Header{"Retry-After": []string{now.Add(-time.Hour).UTC().Format(http.TimeFormat)}}}
	if err := blame(p, "m", past, &refusal{429, "slow down"}, now); !errors.As(err, &gone) ||
		!gone.Until.After(now) {
		t.Fatalf("past Retry-After: %+v %v", gone, err)
	}
	for _, tc := range []struct {
		err  error
		free bool
	}{
		{&refusal{400, "bad"}, true},                        // nothing generated
		{&Problem{Provider: "box"}, true},                   // refused before work
		{&unreachable{why: "dial", sent: false}, true},      // never reached it
		{&unreachable{why: "broke off", sent: true}, false}, // may have worked
		{errors.New("claude: no result"), false},            // unknown: may have read it all
	} {
		if free(tc.err) != tc.free {
			t.Errorf("free(%v) = %v, want %v", tc.err, free(tc.err), tc.free)
		}
	}
	// No result and stderr says logged out: a sign-out, not a step strike.
	_, err := readClaude(nil, structured(core.Task{}), "e1", "exit 1: Not logged in", now)
	if !errors.As(err, &gone) || !gone.LoggedOut {
		t.Fatalf("logged-out stderr: %+v %v", gone, err)
	}
}

// A hard failure with no result records estimated usage, never plain zero:
// Claude Code dying mid-call, and a metered Anthropic reply breaking off
// (where the cost counted is the amount set aside for the call).
func TestHardFailureUsageIsEstimatedNotZero(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "claude")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\ncat >/dev/null\necho died >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	c := config()
	c.Claude = bin
	r := open(t, c)
	task := core.Task{Profile: "ada", Spec: core.Spec{Goal: "g", Brief: strings.Repeat("brief ", 100)}}
	rep, err := r.Call(context.Background(), task, core.ModelRequested{Tier: core.TierOrchestrator,
		Model: "sonnet", Plan: core.Plan{Provider: "a1", Billing: Subscription}})
	if err == nil || !rep.Usage.Estimated || rep.Usage.TokensIn <= 0 || rep.Usage.TokensOut != 0 {
		t.Fatalf("claude no-result usage: %+v %v", rep.Usage, err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		io.WriteString(w, `{"model":"m","usage":`) // breaks off mid-reply
	}))
	t.Cleanup(srv.Close)
	c2 := Config{
		People:    []Person{{Name: "ada", Owner: true}},
		Providers: []Provider{{ID: "api", Name: "api", Kind: "compatible", Billing: Metered, Owner: "ada", URL: srv.URL, Slots: 1}},
		Chains: map[string]map[string]Chain{"ada": {core.TierOrchestrator: {OnFallback: Tell,
			Steps: []Step{{Provider: "api", Model: "m", PriceIn: f(3), PriceOut: f(15)}}}}},
		DailyUSD: map[string]float64{"ada": 5},
	}.fill()
	r2 := open(t, c2)
	r2.cfg.Providers[0].Kind = "anthropic" // its address is fixed in config; point the call at the stand-in
	plan := core.Plan{Provider: "api", Billing: Metered, MaxTokens: 1000, PriceIn: 3, PriceOut: 15, ReservedUSD: 0.25}
	rep, err = r2.Call(context.Background(), task, core.ModelRequested{Tier: core.TierOrchestrator,
		Model: "m", Plan: plan})
	if err == nil || !rep.Usage.Estimated || rep.Usage.TokensIn <= 0 ||
		rep.Usage.CostUSD != plan.ReservedUSD {
		t.Fatalf("anthropic broke-off usage: %+v reserved %v err %v", rep.Usage, plan.ReservedUSD, err)
	}

	// A refusal that generated nothing stays honestly zero, unestimated.
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.WriteHeader(400)
		io.WriteString(w, `{"error":"bad request"}`)
	}))
	t.Cleanup(srv2.Close)
	c2.Providers[0].URL = srv2.URL
	r3 := open(t, c2)
	r3.cfg.Providers[0].Kind = "anthropic"
	rep, err = r3.Call(context.Background(), task, core.ModelRequested{Tier: core.TierOrchestrator,
		Model: "m", Plan: plan})
	if err == nil || rep.Usage.Estimated || rep.Usage.TokensIn != 0 || rep.Usage.CostUSD != 0 {
		t.Fatalf("refusal usage: %+v %v", rep.Usage, err)
	}
}
