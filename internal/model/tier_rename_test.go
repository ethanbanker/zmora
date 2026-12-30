package model

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"zmora/internal/core"
)

// A config saved before the tier rename loads with its chains renamed:
// the worker chain becomes the orchestrator chain (that is what chat
// always ran on), the separate old orchestrator chain is dropped, local
// becomes helpers and light becomes small. Steps, order and limits do
// not change, and the harness's own work (title) is untouched.
func TestLoadRenamesOldTierChains(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "config.json")
	old := `{
	  "format": 1,
	  "people": [{"name": "ada", "owner": true}],
	  "providers": [
	    {"id": "sub", "name": "Plan", "kind": "claude-code", "owner": "ada", "slots": 2, "login_dir": "/x", "account": "ada@x"},
	    {"id": "box", "name": "Box", "kind": "local", "owner": "ada", "url": "http://127.0.0.1:8080/v1", "slots": 8}
	  ],
	  "chains": {"ada": {
	    "orchestrator": {"on_fallback": "ask", "steps": [{"provider": "sub", "model": "opus"}]},
	    "worker": {"on_fallback": "tell", "daily_usd": 3, "steps": [{"provider": "sub", "model": "sonnet"}, {"provider": "box", "model": "caldera"}, {"provider": "box", "model": "9b"}]},
	    "local": {"on_fallback": "tell", "steps": [{"provider": "box", "model": "caldera"}, {"provider": "box", "model": "9b"}, {"provider": "sub", "model": "haiku"}]},
	    "light": {"on_fallback": "tell", "steps": [{"provider": "box", "model": "9b"}, {"provider": "sub", "model": "haiku"}]},
	    "deep": {"on_fallback": "tell", "steps": [{"provider": "sub", "model": "opus"}]},
	    "title": {"on_fallback": "tell", "steps": [{"provider": "box", "model": "side"}, {"provider": "box", "model": "9b"}]}
	  }},
	  "daily_usd": {"ada": 5}
	}`
	if err := os.WriteFile(file, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(file)
	if err != nil {
		t.Fatal(err)
	}
	chains := c.Chains["ada"]
	for _, gone := range []string{"worker", "local", "light"} {
		if _, ok := chains[gone]; ok {
			t.Errorf("old chain %q survived the rename", gone)
		}
	}
	models := func(tier string) string {
		var out []string
		for _, s := range chains[tier].Steps {
			out = append(out, s.Provider+"/"+s.Model)
		}
		return strings.Join(out, ",")
	}
	// The worker chain, not the old orchestrator chain, is orchestrator now.
	if got := models(core.TierOrchestrator); got != "sub/sonnet,box/caldera,box/9b" {
		t.Errorf("orchestrator chain = %s, want the old worker chain", got)
	}
	if chains[core.TierOrchestrator].DailyUSD != 3 || chains[core.TierOrchestrator].OnFallback != Tell {
		t.Errorf("orchestrator chain limits = %+v, want the worker chain's", chains[core.TierOrchestrator])
	}
	if got := models(core.TierHelpers); got != "box/caldera,box/9b,sub/haiku" {
		t.Errorf("helpers chain = %s, want the old local chain", got)
	}
	if got := models(core.TierSmall); got != "box/9b,sub/haiku" {
		t.Errorf("small chain = %s, want the old light chain", got)
	}
	if got := models(core.TierDeep); got != "sub/opus" {
		t.Errorf("deep chain = %s", got)
	}
	if got := models(core.RoleTitle); got != "box/side,box/9b" {
		t.Errorf("title chain = %s, want it untouched", got)
	}
	// Old names still resolve when a caller asks by them.
	if got := c.Chain("ada", "worker"); len(got.Steps) != 3 || got.Steps[0].Model != "sonnet" {
		t.Errorf("Chain(worker) = %+v", got)
	}
	if got := c.Chain("ada", "local"); len(got.Steps) != 3 {
		t.Errorf("Chain(local) = %+v", got)
	}
	// Saving writes the new format and the new names only.
	if err := saveConfig(file, c); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(file)
	if !strings.Contains(string(b), `"format": 2`) || strings.Contains(string(b), `"worker"`) ||
		strings.Contains(string(b), `"local":`) || strings.Contains(string(b), `"light"`) {
		t.Errorf("saved config still speaks the old names:\n%s", b)
	}
	if _, err := Load(file); err != nil {
		t.Fatal(err)
	}
}

// Where there is no worker chain, the old orchestrator chain keeps its
// name and becomes the chat chain, so nobody loses their only models.
// Where a chain already sits under its new name, it wins over the old.
func TestMigrateChainsKeepsOnlyChain(t *testing.T) {
	c := Config{Chains: map[string]map[string]Chain{
		"ada": {"orchestrator": {OnFallback: Tell, Steps: []Step{{Provider: "sub", Model: "opus"}}}},
		"ben": {
			"helpers": {OnFallback: Tell, Steps: []Step{{Provider: "box", Model: "new"}}},
			"local":   {OnFallback: Tell, Steps: []Step{{Provider: "box", Model: "old"}}},
			"swarm":   {OnFallback: Tell, Steps: []Step{{Provider: "box", Model: "swarm"}}},
		},
	}}
	c.migrateChains()
	if got := c.Chains["ada"][core.TierOrchestrator].Steps; len(got) != 1 || got[0].Model != "opus" {
		t.Errorf("only orchestrator chain = %+v, want it kept", got)
	}
	if got := c.Chains["ben"][core.TierHelpers].Steps; len(got) != 1 || got[0].Model != "new" {
		t.Errorf("helpers chain = %+v, want the new-name chain to win", got)
	}
	if len(c.Chains["ben"]) != 1 {
		t.Errorf("ben chains = %v, want only helpers", c.Chains["ben"])
	}
}
