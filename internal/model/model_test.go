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
	"testing"
	"time"

	"zmora/internal/core"
)

func f(x float64) *float64 { return &x }

// config has two people: ada, an owner with two Claude accounts, a metered API
// and a server of her own, and ben with one account.
func config() Config {
	claude := func(id, owner, dir string) Provider {
		return Provider{ID: id, Name: id, Kind: "claude-code", Owner: owner, LoginDir: dir, Account: id + "@x", Slots: 1}
	}
	return Config{
		People: []Person{{Name: "ada", Owner: true}, {Name: "ben"}},
		Providers: []Provider{claude("a1", "ada", "/a"), claude("a2", "ada", "/b"), claude("b1", "ben", "/c"),
			{ID: "api", Name: "api", Kind: "openai", Owner: "ada", Slots: 2},
			{ID: "box", Name: "box", Kind: "local", Owner: "ada", URL: "http://127.0.0.1:1", Slots: 4}},
		Chains: map[string]map[string]Chain{
			"ada": {core.TierOrchestrator: {OnFallback: Tell, Steps: []Step{{Provider: "a1", Model: "m"}, {Provider: "a2", Model: "m"}, {Provider: "api", Model: "big", PriceIn: f(1), PriceOut: f(10)}}},
				core.TierHelpers: {OnFallback: Tell, Steps: []Step{{Provider: "box", Model: "m", Temperature: f(0.1)}}}},
			"ben": {core.TierOrchestrator: {OnFallback: Tell, Steps: []Step{{Provider: "b1", Model: "m"}}}},
		},
		DailyUSD: map[string]float64{},
	}.fill()
}

func open(t *testing.T, c Config) *Router {
	t.Helper()
	dir := t.TempDir()
	if err := writeFile(dir+"/config.json", c); err != nil {
		t.Fatal(err)
	}
	r, err := Open(dir+"/config.json", dir+"/keys.json")
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestFreshInstallIsEmptyAndWorks(t *testing.T) {
	dir := t.TempDir()
	r, err := Open(dir+"/config.json", dir+"/keys.json")
	if err != nil {
		t.Fatal(err)
	}
	if c := r.Config(); len(c.People)+len(c.Providers)+len(c.Chains)+len(c.DailyUSD) != 0 {
		t.Fatalf("a fresh install has something in it: %+v", c)
	}
	_, err = r.Choose(core.Task{Profile: "ada"}, core.TierOrchestrator, nil)
	if err == nil {
		t.Fatal("something was chosen with nothing set up")
	}
	// Keys are kept apart and only for this user to read.
	err = r.Update(func(c *Config) error {
		c.People = []Person{{Name: "ada", Owner: true}}
		c.Providers = []Provider{{ID: "api", Name: "api", Kind: "openai", Owner: "ada", Slots: 1}}
		return nil
	}, map[string]string{"api": "sk-secret"})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(dir + "/config.json")
	fi, err := os.Stat(dir + "/keys.json")
	if err != nil || strings.Contains(string(b), "sk-secret") || fi.Mode().Perm() != 0o600 {
		t.Fatal("the key is in the configuration, or readable by others", err)
	}
	// Removing the provider removes its key.
	r.Update(func(c *Config) error { c.Providers = nil; return nil }, nil)
	if b, _ := os.ReadFile(dir + "/keys.json"); strings.Contains(string(b), "sk-secret") {
		t.Fatal("the key was left behind")
	}
}

func TestConfigRefusesUnsafeSettings(t *testing.T) {
	if err := config().check(); err != nil {
		t.Fatal(err)
	}
	step := func(c *Config, tier string, change func(*Step)) { change(&c.Chains["ada"][tier].Steps[0]) }
	for want, change := range map[string]func(*Config){
		"at least 4096":            func(c *Config) { step(c, core.TierHelpers, func(s *Step) { s.MaxTokens = 700 }) },
		"at most 0.2":              func(c *Config) { step(c, core.TierHelpers, func(s *Step) { s.Temperature = f(0.9) }) },
		"does not exist":           func(c *Config) { c.Providers[0].Owner = "" },
		"the same sign-in":         func(c *Config) { c.Providers[1].LoginDir = "/a/" },
		"unknown kind":             func(c *Config) { c.Providers[3].Kind = "nope" },
		"how much each person":     func(c *Config) { c.Providers[3].Shared = true },
		"not theirs":               func(c *Config) { step(c, core.TierOrchestrator, func(s *Step) { s.Provider = "b1" }) },
		"only an owner can add":    func(c *Config) { c.Providers[4].Owner = "ben" },
		"tell, ask or stop":        func(c *Config) { c.Chains["ben"][core.TierOrchestrator] = Chain{OnFallback: "silent"} },
		"somebody has to be an ow": func(c *Config) { c.People[0].Owner = false },
	} {
		c := config()
		change(&c)
		if err := c.check(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want %q, got %v", want, err)
		}
	}
}

func TestTeamSubscriptionSharingIsExplicitOptIn(t *testing.T) {
	c := config()
	if c.Providers[0].MayUse("ben") {
		t.Fatal("subscription shared by default")
	}
	c.Providers[0].Shared = true
	c.Chains["ben"][core.TierOrchestrator] = Chain{OnFallback: Tell, Steps: []Step{{Provider: "a1", Model: "sonnet"}}}
	if err := c.check(); err != nil {
		t.Fatal(err)
	}
	if !c.Providers[0].MayUse("ben") {
		t.Fatal("explicitly shared team subscription not usable")
	}
}

func TestAccountsStayWithTheirOwner(t *testing.T) {
	r := open(t, config())
	now := time.Now()
	r.now = func() time.Time { return now }
	spent := 0.0
	uses := func(who string) string {
		c, err := r.Choose(core.Task{Profile: who, Spec: core.Spec{Lifetime: core.Ephemeral}}, core.TierOrchestrator, func(string, string, string) (float64, error) { return spent, nil })
		if err != nil {
			return err.Error()
		}
		return c.Provider
	}
	if got := uses("ada"); !strings.Contains(got, "not") {
		t.Fatalf("an unchecked account was used: %s", got)
	}
	for _, id := range []string{"a1", "a2", "b1", "api"} {
		s := r.of(id)
		s.checked, s.signedIn = now, true
	}
	r.secrets = map[string]string{"api": "k"}
	if got := uses("ada"); got != "a1" {
		t.Fatal(got)
	}
	r.Rest("a1", now.Add(time.Hour), "limit")
	if got := uses("ada"); got != "a2" {
		t.Fatal(got)
	}
	// Both rest. The next one charges, and without a budget it is not used.
	r.Rest("a2", now.Add(2*time.Hour), "limit")
	if got := uses("ada"); !strings.Contains(got, "budget") {
		t.Fatalf("used %s", got)
	}
	r.cfg.DailyUSD["ada"] = 1
	if got := uses("ada"); got != "api" {
		t.Fatal(got)
	}
	if spent = 1; !strings.Contains(uses("ada"), "budget") {
		t.Fatal("the budget is used up, yet: ", uses("ada"))
	}
	spent = 0
	r.cfg.Chains["ada"][core.TierOrchestrator].Steps[2].PriceOut = nil
	if got := uses("ada"); !strings.Contains(got, "price") {
		t.Fatalf("used without a price: %s", got)
	}
	if got := uses("ben"); got != "b1" {
		t.Fatal(got)
	}
	now = now.Add(61 * time.Minute)
	if got := uses("ada"); got != "a1" {
		t.Fatalf("a1 is back, got %s", got)
	}
	// Even a request that names someone else's account is refused.
	_, err := r.Call(context.Background(), core.Task{Profile: "ada"}, core.ModelRequested{Tier: core.TierOrchestrator, Plan: core.Plan{Provider: "b1"}})
	if err == nil {
		t.Fatal("ada's work ran on ben's account")
	}
}

func TestReadClaude(t *testing.T) {
	now := time.Unix(1798168000, 0)
	read := func(lines ...string) (Reply, *Problem, error) {
		rep, err := readClaude([]byte(strings.Join(lines, "\n")), structured(core.Task{}), "e1", "exit 1", now)
		var p *Problem
		errors.As(err, &p)
		return rep, p, err
	}
	const ok = `{"type":"result","subtype":"success","total_cost_usd":0.01,"usage":{"input_tokens":2,"cache_creation_input_tokens":10,"output_tokens":5},"modelUsage":{"claude-x":{"outputTokens":5}},"structured_output":{"kind":"blocked","reason":"r"}}`
	rate := func(s string) string { return `{"type":"rate_limit_event","rate_limit_info":` + s + `}` }

	rep, _, err := read(rate(`{"status":"allowed","resetsAt":1798186200}`), ok)
	if err != nil || rep.Rest != nil || rep.Action.Reason != "r" || rep.Usage.TokensIn != 12 || rep.Model != "claude-x" {
		t.Fatalf("%+v %v", rep, err)
	}
	// Extra usage costs money: keep the answer, stop using the login.
	rep, _, err = read(rate(`{"status":"allowed","isUsingOverage":true,"resetsAt":1798186200}`), rate(`{"status":"allowed"}`), ok)
	if err != nil || rep.Rest == nil || rep.Rest.Until.Unix() != 1798186200 {
		t.Fatalf("%+v %v", rep, err)
	}
	_, p, err := read(rate(`{"status":"rejected","rateLimitType":"five_hour","resetsAt":1798186200}`),
		`{"type":"result","subtype":"success","is_error":true,"api_error_status":429,"result":"You've hit your 5-hour limit"}`)
	if p == nil || p.Until.Unix() != 1798186200 {
		t.Fatal(err)
	}
	if _, p, err = read(`{"type":"result","is_error":true,"result":"You've hit your weekly limit"}`); p == nil || p.Until != now.Add(unknownReset) {
		t.Fatal(err)
	}
	if _, p, err = read(`{"type":"result","is_error":true,"api_error":"no_credential","api_error_status":null,"result":"Not logged in"}`); p == nil {
		t.Fatal(err)
	}
	// Overloaded at their end rests the login briefly (not a sign-out), so
	// the chain falls through instead of striking the step and retrying it.
	if _, p, err = read(`{"type":"result","is_error":true,"api_error_status":529,"result":"overloaded"}`); p == nil || p.LoggedOut || !p.Until.After(now) {
		t.Fatal(p, err)
	}
	if _, p, err = read(`{"type":"result","is_error":true,"api_error_status":500,"result":"boom"}`); p == nil || p.LoggedOut {
		t.Fatal(p, err)
	}
	// A plain error is the call's problem, not the login's.
	if _, p, err = read(`{"type":"result","is_error":true,"api_error_status":400,"result":"bad request"}`); p != nil || err == nil {
		t.Fatal(p, err)
	}
	if _, p, err = read(""); p != nil || err == nil {
		t.Fatal(p, err)
	}
}

// A stand-in CLI records what it was given.
func TestClaudeCallCannotUseAnAPIKey(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "claude")
	os.WriteFile(bin, []byte("#!/bin/sh\nenv > "+dir+"/env\nif [ \"$1\" = auth ]; then echo '{\"loggedIn\":true,\"authMethod\":\"claude.ai\",\"apiProvider\":\"firstParty\",\"email\":\"other@x\"}'; exit; fi\ncat >/dev/null\necho '{\"type\":\"result\",\"structured_output\":{\"kind\":\"blocked\",\"reason\":\"x\"}}'\n"), 0o755)
	t.Setenv("ANTHROPIC_API_KEY", "leak")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "leak")
	c := config()
	c.Claude = bin
	r := open(t, c)
	if s, _ := r.Check(context.Background(), "a1"); s.State != "signed-out" || !strings.Contains(s.Detail, "different account") {
		t.Fatalf("%+v", s)
	}
	task := core.Task{Profile: "ada", Spec: core.Spec{Goal: "g", Brief: "b"}}
	if _, err := r.Call(context.Background(), task, core.ModelRequested{Tier: core.TierOrchestrator, Model: "sonnet", Plan: core.Plan{Provider: "a1", Billing: Subscription}}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(dir + "/env")
	if strings.Contains(string(b), "leak") || !strings.Contains(string(b), "CLAUDE_CONFIG_DIR=/a") {
		t.Fatalf("environment:\n%s", b)
	}
}

// Claude Code has tools of its own: it could read and write files, run commands
// and reach the web outside the sandbox. A call switches all of that off, and
// whatever settings or servers its folder names, and makes one turn only.
func TestClaudeCodeGetsNoToolsOfItsOwn(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "claude")
	os.WriteFile(bin, []byte("#!/bin/sh\nprintf '%s\\0' \"$@\" > "+dir+"/args\ncat >/dev/null\necho '{\"type\":\"result\",\"structured_output\":{\"kind\":\"blocked\",\"reason\":\"x\"}}'\n"), 0o755)
	task := core.Task{Profile: "ada", Spec: core.Spec{Goal: "g", Brief: "b"}}
	req := core.ModelRequested{Tier: core.TierOrchestrator, Model: "sonnet", Plan: core.Plan{Provider: "a1", Billing: Subscription}}
	if _, err := callClaude(context.Background(), bin, Provider{ID: "a1", LoginDir: dir}, task, req, time.Now()); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(dir + "/args")
	args := strings.Split(strings.TrimSuffix(string(b), "\x00"), "\x00")
	value := func(flag string) (string, bool) {
		for i, a := range args {
			if a == flag && i+1 < len(args) {
				return args[i+1], true
			}
		}
		return "", false
	}
	for flag, want := range map[string]string{"--tools": "", "--setting-sources": "", "--max-turns": "1"} {
		if got, ok := value(flag); !ok || got != want {
			t.Errorf("%s is %q (given: %v), want %q", flag, got, ok, want)
		}
	}
	for _, flag := range []string{"--strict-mcp-config", "--no-session-persistence"} {
		if !slices.Contains(args, flag) {
			t.Errorf("no %s", flag)
		}
	}
	for _, a := range args {
		for _, bad := range []string{"--mcp-config", "--allowedTools", "--allowed-tools", "--add-dir", "--dangerously-skip-permissions", "--permission-mode", "--settings", "--continue", "--resume"} {
			if a == bad || strings.HasPrefix(a, bad+"=") {
				t.Errorf("it was given %s", a)
			}
		}
	}
}

func TestLocalRequestCarriesItsSettings(t *testing.T) {
	var sent map[string]any
	reply := `data: {"model":"m","choices":[{"finish_reason":"tool_calls","delta":{"tool_calls":[{"index":0,"function":{"name":"shell","arguments":"{\"command\":\"ls\"}"}}]}}],"usage":{"completion_tokens":7}}` + "\n\n"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&sent)
		io.WriteString(w, reply)
	}))
	defer srv.Close()
	c := config()
	c.Providers[4].URL = srv.URL
	r := open(t, c)
	task := core.Task{Profile: "ada", Tier: core.TierHelpers, Spec: core.Spec{Goal: "g", Brief: "b", Lifetime: core.Ephemeral, Capabilities: []string{"work"}}}
	ch, err := r.Choose(task, core.TierHelpers, nil)
	if err != nil || ch.Plan.Billing != Free || ch.Provider != "box" {
		t.Fatal(ch, err)
	}
	req := core.ModelRequested{Tier: core.TierHelpers, Model: ch.Model, Plan: ch.Plan}
	rep, err := r.Call(context.Background(), task, req)
	if err != nil || rep.Action.Tool != "shell" || rep.Usage.TokensOut != 7 {
		t.Fatalf("%+v %v", rep, err)
	}
	if sent["temperature"] != 0.1 || sent["max_tokens"] != 8192.0 || sent["model"] != "m" || sent["tool_choice"] != "required" {
		t.Fatalf("sent %v", sent)
	}
	reply = `data: {"choices":[{"finish_reason":"length","delta":{"content":""}}]}` + "\n\n"
	if rep, _ = r.Call(context.Background(), task, req); rep.Action.Kind != core.ActInvalid {
		t.Fatalf("a truncated reply was accepted: %+v", rep)
	}
}
