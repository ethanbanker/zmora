package model

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// D5: a config that would let anything risky pass without a person is no config.
func TestApprovalsCannotBeAutomatic(t *testing.T) {
	raw := []byte("{}")
	load := func(class, how string) error {
		var c map[string]any
		if err := json.Unmarshal(raw, &c); err != nil {
			t.Fatal(err)
		}
		c["approvals"] = map[string]string{class: how}
		b, _ := json.Marshal(c)
		f := t.TempDir() + "/c.json"
		os.WriteFile(f, b, 0o600)
		_, err := Load(f)
		return err
	}
	for _, class := range []string{"destructive", "spend", "external-write"} {
		for _, how := range []string{"auto", "never", "", "Ask"} {
			if err := load(class, how); err == nil || !strings.Contains(err.Error(), "approvals."+class) {
				t.Errorf("%s=%q: %v", class, how, err)
			}
		}
		if err := load(class, "ask"); err != nil {
			t.Error(err)
		}
	}
	if load("destructve", "ask") == nil {
		t.Error("a misspelt class was accepted")
	}
	if err := load("work", "ask"); err != nil {
		t.Error(err)
	}
}
