package daemon

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// The night behind the home page was made by an agent outside: what it may hold stays
// checked, whoever changes it next. How it looks is measured by accept/night.py.
func TestNightKeepsItsRules(t *testing.T) {
	css, err := os.ReadFile("web/ui/night.css")
	if err != nil {
		t.Fatal(err)
	}
	html, err := os.ReadFile("web/ui/night.html")
	if err != nil {
		t.Fatal(err)
	}
	if len(css) > 10000 || len(html) > 6000 {
		t.Fatalf("too big: %d and %d bytes", len(css), len(html))
	}
	for _, no := range []string{"url(", "@import", "expression", "--needs", "--bad", "--act", "--focus"} {
		if strings.Contains(string(css), no) {
			t.Errorf("night.css has %s", no)
		}
	}
	if m := regexp.MustCompile(`(?i)<script|<style|<img|<a[ >]|\son\w+=|https?:|style=|\{\{`).FindString(string(html)); m != "" {
		t.Errorf("night.html has %q", m)
	}
	if words := strings.TrimSpace(regexp.MustCompile(`<[^>]*>`).ReplaceAllString(string(html), "")); words != "" {
		t.Errorf("night.html has words: %q", words)
	}
	// The backdrop is static command-line texture; if animation ever returns
	// it must sit behind a no-preference gate.
	motion := strings.Index(string(css), "(prefers-reduced-motion: no-preference)")
	if first := strings.Index(string(css), "animation:"); first >= 0 && (motion < 0 || first < motion) {
		t.Error("something moves for people who asked for no motion")
	}
	other, err := os.ReadFile("web/ui/ui.css")
	if err != nil {
		t.Fatal(err)
	}
	if regexp.MustCompile(`(?m)(^|})\.night[ {:]`).Match(other) {
		t.Error("ui.css styles .night itself, which belongs to night.css")
	}
}
