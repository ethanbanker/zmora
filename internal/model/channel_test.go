package model

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestChannelTokenLivesWithTheKeysAndIsForgotten(t *testing.T) {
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
	token := "123456:a-token-that-is-long-enough"
	if err := r.SetChannel("ada", Channel{Kind: "telegram", Label: "@bot"}, token); err != nil {
		t.Fatal(err)
	}
	if err := r.SetChannel("ada", Channel{Kind: "carrier-pigeon"}, token); err == nil {
		t.Fatal("an unknown messaging app was accepted")
	}
	if b, _ := os.ReadFile(filepath.Join(d, "config.json")); strings.Contains(string(b), "a-token") {
		t.Fatal("the token is in config.json")
	}
	// An unrelated settings change keeps the token; removal forgets it.
	if err := r.Update(func(c *Config) error { return nil }, nil); err != nil {
		t.Fatal(err)
	}
	if r.ChannelToken("ada", "telegram") != token {
		t.Fatal("the token was pruned while the channel stands")
	}
	if err := r.UpdateChannel("ada", "telegram", func(c *Channel) error {
		c.ChatID, c.Offset = "42", 9
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if p, _ := r.Config().Person("ada"); !p.Channels[0].Paired() || p.Channels[0].Offset != 9 {
		t.Fatalf("channel after update: %+v", p.Channels[0])
	}
	if err := r.RemoveChannel("ada", "telegram"); err != nil {
		t.Fatal(err)
	}
	if r.ChannelToken("ada", "telegram") != "" {
		t.Fatal("the token survived removal")
	}
	if err := r.UpdateChannel("ada", "telegram", func(c *Channel) error { return nil }); err == nil {
		t.Fatal("updating a removed channel worked")
	}
}
