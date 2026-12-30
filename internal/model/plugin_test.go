package model

import (
	"path/filepath"
	"testing"

	"zmora/internal/core"
)

func TestPluginVersions(t *testing.T) {
	d := t.TempDir()
	r, err := Open(filepath.Join(d, "config.json"), filepath.Join(d, "keys.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Update(func(c *Config) error {
		c.People = []Person{{Name: "ada", Owner: true}}
		return nil
	}, nil); err != nil {
		t.Fatal(err)
	}
	mk := func(v string) core.Plugin {
		return core.Plugin{Name: "word-tools", Version: v, Description: "Counts.",
			Tools: []core.PluginToolDef{{Name: "count", About: "Count.", Class: core.ClassRead}},
			Code:  "print(0)\n", InstalledBy: "the agent in task t_1", InstalledAt: "2026-12-29T00:00:00Z"}
	}
	if err := r.InstallPlugin("ada", mk("1.0.0")); err != nil {
		t.Fatal(err)
	}
	if err := r.InstallPlugin("ada", mk("1.1.0")); err != nil {
		t.Fatal(err)
	}
	cur, ok := r.PluginOf("ada", "word-tools")
	if !ok || cur.Version != "1.1.0" || !cur.Enabled {
		t.Fatalf("current = %+v %v", cur, ok)
	}
	// Rollback: switch the older version back on.
	if err := r.SetPluginEnabled("ada", "word-tools", "1.0.0", true); err != nil {
		t.Fatal(err)
	}
	if cur, _ = r.PluginOf("ada", "word-tools"); cur.Version != "1.0.0" {
		t.Fatal("rollback did not take:", cur.Version)
	}
	// Off is revocation.
	if err := r.SetPluginEnabled("ada", "word-tools", "1.0.0", false); err != nil {
		t.Fatal(err)
	}
	if _, ok = r.PluginOf("ada", "word-tools"); ok {
		t.Fatal("switched off but still offered")
	}
	if err := r.RemovePlugin("ada", "word-tools"); err != nil {
		t.Fatal(err)
	}
	if n := len(r.Plugins("ada")); n != 0 {
		t.Fatal("remove left", n)
	}
	if err := r.InstallPlugin("ada", core.Plugin{Name: "Bad"}); err == nil {
		t.Fatal("bad manifest installed")
	}
}

func TestOpenConnection(t *testing.T) {
	d := t.TempDir()
	r, err := Open(filepath.Join(d, "config.json"), filepath.Join(d, "keys.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Update(func(c *Config) error {
		c.People = []Person{{Name: "ada", Owner: true}}
		return nil
	}, nil); err != nil {
		t.Fatal(err)
	}
	open := Connection{ID: "openmeteo", Name: "Open-Meteo", Base: "https://api.open-meteo.com",
		Header: "Authorization", Open: true}
	if err := r.Connect("ada", open, ""); err != nil {
		t.Fatal("no-key connect refused:", err)
	}
	if _, key, _, ok := r.ConnectionKey("ada", "openmeteo"); !ok || key != "" {
		t.Fatalf("open key = %q ok=%v", key, ok)
	}
	if err := r.Connect("ada", open, "secret-key-123"); err == nil {
		t.Fatal("a key was given to one that needs none")
	}
	bad := open
	bad.Send = true
	if err := r.Connect("ada", bad, ""); err == nil {
		t.Fatal("open+send accepted")
	}
	bad = open
	bad.Base = "http://api.example.com"
	if err := r.Connect("ada", bad, ""); err == nil {
		t.Fatal("open+http accepted")
	}
	// Keyed, then back to open: the stored key is deleted, not kept.
	keyed := open
	keyed.Open = false
	if err := r.Connect("ada", keyed, "secret-key-123"); err != nil {
		t.Fatal(err)
	}
	if err := r.Connect("ada", open, ""); err != nil {
		t.Fatal(err)
	}
	if _, key, _, ok := r.ConnectionKey("ada", "openmeteo"); !ok || key != "" {
		t.Fatalf("key survived going open: %q", key)
	}
}
