package core

import (
	"encoding/json"
	"strings"
	"testing"
)

func scratchPlugin() Plugin {
	return Plugin{Name: "word-tools", Version: "1.0.0", Description: "Counts words.",
		Tools: []PluginToolDef{{Name: "count", About: "Count words in text.", Class: ClassRead,
			Input: json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}}}`)}},
		Code: "import sys, json\nprint(len(json.load(sys.stdin).get('text','').split()))\n", Why: "tests",
		Author: Provenance{Provider: "claude-code", Model: "claude-sonnet", Billing: BillingSubscription}}
}

func TestPluginManifestAndCardPolicy(t *testing.T) {
	p := scratchPlugin()
	if why := PluginProblem(p); why != "" {
		t.Fatal(why)
	}
	if why := PluginCardWhy(p, true); why != "" {
		t.Error("pure local compute from a trusted owner is card-free, got", why)
	}
	if why := PluginCardWhy(p, false); why == "" {
		t.Error("anybody else gets a card")
	}
	// The authoring model is part of the line: free/local-authored (or
	// unknown-authored) standing code cards even from a trusted owner.
	free := p
	free.Author = Provenance{Provider: "steam-engine", Model: "qwen4-caldera", Billing: BillingFree}
	if why := PluginCardWhy(free, true); !strings.Contains(why, "free/local") {
		t.Error("free/local-authored plugin must card, got", why)
	}
	unknown := p
	unknown.Author = Provenance{}
	if why := PluginCardWhy(unknown, true); why == "" {
		t.Error("unknown-authored plugin must card")
	}
	if p.ToolName("count") != "word_tools_count" {
		t.Error(p.ToolName("count"))
	}
	if _, _, tool, hash, ok := PluginOf(p.Command("count")); !ok || tool != "count" || hash != p.Hash() {
		t.Error("command does not read back")
	}
	q := p
	q.Code += "# changed\n"
	if q.Hash() == p.Hash() || q.CodeHash() == p.CodeHash() {
		t.Error("hashes must bind the code")
	}
	// Permissions must match tool classes exactly.
	net := p
	net.Tools = []PluginToolDef{{Name: "fetch", About: "Fetch.", Class: ClassExternalRead}}
	if why := PluginProblem(net); !strings.Contains(why, "network") {
		t.Error("undeclared network accepted:", why)
	}
	net.Permissions = []string{"network"}
	if why := PluginProblem(net); why != "" {
		t.Error(why)
	}
	if why := PluginCardWhy(net, true); why == "" {
		t.Error("network plugin must get a card even for a trusted owner")
	}
	unused := p
	unused.Permissions = []string{"spend"}
	if why := PluginProblem(unused); why == "" {
		t.Error("unused permission accepted")
	}
	for _, bad := range []Plugin{
		{Name: "Bad Name", Version: "1.0.0", Description: "x", Tools: p.Tools, Code: "x"},
		{Name: "ok", Version: "1.0", Description: "x", Tools: p.Tools, Code: "x"},
		{Name: "ok", Version: "1.0.0", Description: "x", Code: "x"},
		{Name: "ok", Version: "1.0.0", Description: "x", Tools: p.Tools},
		{Name: "ok", Version: "1.0.0", Description: "x", Code: "x",
			Tools: []PluginToolDef{{Name: "a", About: "x", Class: "magic"}}},
		{Name: "ok", Version: "1.0.0", Description: "x", Code: "x", Permissions: []string{"root"},
			Tools: []PluginToolDef{{Name: "a", About: "x", Class: ClassRead}}},
	} {
		if why := PluginProblem(bad); why == "" {
			t.Errorf("accepted %+v", bad)
		}
	}
	spend := p
	spend.Tools = []PluginToolDef{{Name: "buy", About: "Buy.", Class: ClassSpend}}
	spend.Permissions = []string{"spend"}
	if why := PluginCardWhy(spend, true); why == "" {
		t.Error("spend plugin must get a card")
	}
}

func TestConnectCardClassification(t *testing.T) {
	open := ConnectAsk{API: "https://api.open-meteo.com", Test: "/v1/forecast?latitude=1&longitude=2"}
	if why := ConnectCardWhy(open, true); why != "" {
		t.Error("no-key public read-only API from a trusted owner is card-free, got", why)
	}
	cases := []struct {
		name string
		ask  ConnectAsk
	}{
		{"known service", ConnectAsk{Service: "github"}},
		{"mcp address", ConnectAsk{Address: "https://mcp.example.com"}},
		{"nothing", ConnectAsk{}},
		{"own network", ConnectAsk{API: "http://192.168." + "1.5:8080", Test: "/x"}},
		{"header means key", ConnectAsk{API: "https://api.example.com", Header: "X-Api-Key", Test: "/x"}},
		{"send", ConnectAsk{API: "https://api.example.com", Test: "/x", Send: true}},
		{"no test path", ConnectAsk{API: "https://api.example.com"}},
	}
	for _, c := range cases {
		if why := ConnectCardWhy(c.ask, true); why == "" {
			t.Errorf("%s: must get a card", c.name)
		}
	}
	if why := ConnectCardWhy(open, false); why == "" {
		t.Error("not a trusted owner: must get a card")
	}
	if !ConnectSend(true) || !ConnectSend("true") || ConnectSend("false") || ConnectSend(nil) {
		t.Error("ConnectSend")
	}
}
