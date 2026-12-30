package hand

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"zmora/internal/core"
)

const countCode = "import sys, json\nd = json.load(sys.stdin)\nprint(len(d.get('text','').split()))\n"

func pluginReq(class string, network bool) Request {
	p := core.Plugin{Name: "word-tools", Version: "1.0.0", Code: countCode}
	req := NewRequest("word_tools_count", class, p.Command("count"), json.RawMessage(`{"text":"a b c"}`))
	req.Plugin = &PluginCall{Code: countCode, CodeHash: p.CodeHash(), Network: network}
	return req
}

// The jail itself cannot run in every environment (AppArmor); these cover the
// refusals before it and the protocol line the jail runs.
func TestPluginPrepareRefusals(t *testing.T) {
	s := &Server{state: t.TempDir()}
	if _, _, err := s.plugin("c1", pluginReq(core.ClassRead, false)); err != nil {
		t.Fatal("plain plugin call refused:", err)
	}
	noCode := pluginReq(core.ClassRead, false)
	noCode.Plugin = nil
	if _, _, err := s.plugin("c1", noCode); err == nil || !strings.Contains(err.Error(), "switched off") {
		t.Error("no code must refuse as switched off:", err)
	}
	badHash := pluginReq(core.ClassRead, false)
	badHash.Plugin.CodeHash = strings.Repeat("0", 64)
	if _, _, err := s.plugin("c1", badHash); err == nil {
		t.Error("hash mismatch accepted")
	}
	if _, _, err := s.plugin("c1", pluginReq(core.ClassRead, true)); err == nil {
		t.Error("network for a read tool accepted")
	}
	big := pluginReq(core.ClassRead, false)
	big.Input = json.RawMessage(`{"text":"` + strings.Repeat("x", core.PluginMaxInput) + `"}`)
	if _, _, err := s.plugin("c1", big); err == nil {
		t.Error("oversize input accepted")
	}
	notObj := pluginReq(core.ClassRead, false)
	notObj.Input = json.RawMessage(`[1,2]`)
	if _, _, err := s.plugin("c1", notObj); err == nil {
		t.Error("non-object input accepted")
	}
}

// The exact command line the jail runs, executed unsandboxed in a temp dir:
// hostile input stays data, never shell.
func TestPluginCommandProtocol(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("no python3")
	}
	dir := t.TempDir()
	p := core.Plugin{Code: countCode}
	if err := os.WriteFile(filepath.Join(dir, ".zmora-plugin-"+p.CodeHash()+".py"), []byte(countCode), 0o600); err != nil {
		t.Fatal(err)
	}
	input := []byte(`{"text":"one two $(touch PWNED) ; rm -rf / three"}`)
	cmd := pluginCommand(p.CodeHash(), "count", input)
	cmd = strings.Replace(cmd, "/tmp/.zmora-plugin-", dir+"/.zmora-plugin-", 1)
	out, err := exec.Command("sh", "-c", cmd).CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if strings.TrimSpace(string(out)) != "9" {
		t.Fatalf("count = %q, want 9", out)
	}
	if _, err := os.Stat(filepath.Join(dir, "PWNED")); err == nil {
		t.Fatal("input was shell-parsed")
	}
}

func TestOpenAccountRefusals(t *testing.T) {
	mk := func(class string, a *Account) Request {
		req := NewRequest("openmeteo_read", class,
			[]string{"connected-account", "openmeteo", "https://api.open-meteo.com"},
			json.RawMessage(`{"path":"/v1/forecast"}`))
		req.Account = a
		return req
	}
	open := &Account{Header: "Authorization", Open: true}
	if _, _, err := account(mk(core.ClassExternalWrite, open)); err == nil {
		t.Error("open account send accepted")
	}
	withSecret := &Account{Header: "Authorization", Open: true, Secret: "secret-key-123"}
	if _, _, err := account(mk(core.ClassExternalRead, withSecret)); err == nil {
		t.Error("open account with a secret accepted")
	}
	local := &Account{Header: "Authorization", Open: true, Local: true}
	if _, _, err := account(mk(core.ClassExternalRead, local)); err == nil {
		t.Error("open account on the own network accepted")
	}
}
