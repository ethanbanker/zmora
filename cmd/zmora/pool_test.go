package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"zmora/internal/core"
	"zmora/internal/model"
)

// A stand-in for the claude CLI. Each config dir says who is signed in and
// whether the plan limit is used up.
const standIn = `#!/bin/sh
d=$CLAUDE_CONFIG_DIR
if [ "$1" = auth ]; then
  if [ -e "$d/out" ]; then echo '{"loggedIn":false}'; exit 1; fi
  echo "{\"loggedIn\":true,\"authMethod\":\"claude.ai\",\"apiProvider\":\"firstParty\",\"email\":\"$(cat $d/who)\",\"loginExpiresAt\":\"$(cat $d/until 2>/dev/null)\"}"; exit
fi
cat >/dev/null
case "$*" in *--model*) ;; *) exit ;; esac # asked which models there are
echo x >> "$d/calls"
if [ -e "$d/out" ]; then
  echo '{"type":"result","subtype":"success","is_error":true,"api_error":"no_credential","result":"Not logged in"}'; exit 1
fi
if [ -e "$d/limit" ]; then
  echo "{\"type\":\"rate_limit_event\",\"rate_limit_info\":{\"status\":\"rejected\",\"rateLimitType\":\"five_hour\",\"resetsAt\":$(cat $d/limit)}}"
  echo '{"type":"result","subtype":"success","is_error":true,"api_error_status":429,"result":"You have hit your 5-hour limit"}'; exit 1
fi
echo '{"type":"result","subtype":"success","total_cost_usd":0.01,"usage":{"output_tokens":5},"structured_output":{"kind":"complete","summary":"s","evidence":{"ran":"x"}}}'
`

func TestPoolFailsOverWithinOneOwnerOnly(t *testing.T) {
	r := newRig(t)
	dir := t.TempDir()
	put := func(p, s string) {
		if err := os.WriteFile(dir+"/"+p, []byte(s), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	put("claude", standIn)
	calls := func(l string) int {
		b, _ := os.ReadFile(dir + "/" + l + "/calls")
		return strings.Count(string(b), "x")
	}
	cfg := model.Config{Claude: dir + "/claude", People: []model.Person{{Name: "ada", Owner: true}, {Name: "ben"}}, Chains: map[string]map[string]model.Chain{"ada": {}, "ben": {}}}
	for _, l := range []struct{ name, owner string }{{"e1", "ada"}, {"e2", "ada"}, {"el", "ben"}} {
		os.Mkdir(dir+"/"+l.name, 0o755)
		put(l.name+"/who", l.name+"@x")
		cfg.Providers = append(cfg.Providers, model.Provider{ID: l.name, Name: l.name, Kind: "claude-code", Owner: l.owner, Account: l.name + "@x", LoginDir: dir + "/" + l.name, Slots: 1})
		ch := cfg.Chains[l.owner][core.TierOrchestrator]
		ch.OnFallback = model.Tell
		ch.Steps = append(ch.Steps, model.Step{Provider: l.name, Model: "m"})
		cfg.Chains[l.owner][core.TierOrchestrator] = ch
	}
	b, _ := json.Marshal(cfg)
	put("config.json", string(b))
	start := func() {
		r.daemon = r.spawn(nil, "daemon", "--data", r.data, "--hand", "http://"+r.ad, "--hand-token-file", r.hdir+"/token", "--config", dir+"/config.json")
		r.waitUp()
	}
	sp := core.Spec{Goal: "g", Brief: "b", Tier: core.TierOrchestrator, Scope: []string{"."}, Output: core.ReadOnly, Verification: "by eye"}

	put("e1/limit", fmt.Sprint(time.Now().Add(time.Hour).Unix()))
	start()
	id := r.must(sp)
	if x := r.settled(id); x.State != core.StateDone || calls("e1") != 1 || calls("e2") != 1 || r.count("", core.EvLoginRested) != 1 {
		t.Fatalf("%s %s; e1 %d e2 %d", x.State, x.Detail, calls("e1"), calls("e2"))
	}

	// The rest period survives a crash: e1 is not tried again.
	kill9(r.daemon)
	start()
	if x := r.settled(r.must(sp)); x.State != core.StateDone || calls("e1") != 1 || calls("e2") != 2 {
		t.Fatalf("%s; e1 %d e2 %d", x.State, calls("e1"), calls("e2"))
	}

	// e2 is signed out as well. The task waits for e1's limit to pass, says
	// why, and touches nobody else's account.
	put("e2/out", "")
	id = r.must(sp)
	r.until(20*time.Second, "the task held", func() bool { return r.task(id).Held != "" })
	if x := r.task(id); !strings.Contains(x.Held, "e1") || !strings.Contains(x.Held, "e2") {
		t.Fatalf("held because: %s", x.Held)
	}
	if calls("el") != 0 || r.count("", core.EvAuthFailed) == 0 {
		t.Fatalf("ben's account was called %d times", calls("el"))
	}

	// Signing in again is enough, without a restart.
	os.Remove(dir + "/e2/out")
	if err := call(r.data, "POST", "/providers/check", nil, nil); err != nil {
		t.Fatal(err)
	}
	if x := r.settled(id); x.State != core.StateDone || calls("el") != 0 {
		t.Fatalf("%s %s", x.State, x.Detail)
	}
}
