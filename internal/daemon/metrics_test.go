package daemon

import (
	"strings"
	"testing"

	"zmora/internal/model"
)

func TestMetricLabelsAreEscaped(t *testing.T) {
	var m metrics
	m.sample("x", 1.5, "a", "q\"b\\c\nd")
	if got, want := m.b.String(), `zmora_x{a="q\"b\\c\nd"} 1.5`+"\n"; got != want {
		t.Fatalf("%q, want %q", got, want)
	}
}

func TestASubscriptionIsNotNamedAfterItsAccount(t *testing.T) {
	sub := model.Provider{ID: "claude-ada-example-com", Kind: "claude-code", Account: "ada@example.com"}
	if l := providerLabel(sub); strings.Contains(l, "ada") || strings.Contains(l, "example") || l != providerLabel(sub) {
		t.Fatal(l)
	}
	if l := providerLabel(model.Provider{ID: "box", Kind: "local", Billing: model.Free}); l != "box" {
		t.Fatal(l)
	}
	cfg := model.Config{}
	for range mostProviders + 3 {
		cfg.Providers = append(cfg.Providers, model.Provider{ID: "p" + strings.Repeat("x", len(cfg.Providers)), Kind: "local", Billing: model.Free})
	}
	l, kinds := providerLabels(cfg), map[string]bool{}
	for _, p := range cfg.Providers {
		kinds[l.of(p.ID)] = true
	}
	if len(kinds) != mostProviders+1 || !kinds["other"] || l.of("gone") != "removed" {
		t.Fatal(len(kinds))
	}
}
