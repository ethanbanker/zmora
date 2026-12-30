package model

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

// Probe asks bare: no tools, no system prompt, and only for a person who may
// use the provider. A subscription provider cannot be asked bare at all.
func TestProbeAsksBare(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&body)
		json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"content": "the answer"}}},
			"usage":   map[string]any{"prompt_tokens": 12, "completion_tokens": 3},
		})
	}))
	defer srv.Close()
	d := t.TempDir()
	r, err := Open(filepath.Join(d, "config.json"), filepath.Join(d, "keys.json"))
	if err != nil {
		t.Fatal(err)
	}
	err = r.Update(func(c *Config) error {
		c.People = []Person{{Name: "ada", Owner: true}, {Name: "ben"}}
		c.Providers = []Provider{
			{ID: "box", Name: "Home box", Kind: "local", Owner: "ada", URL: srv.URL + "/v1", Slots: 2},
			{ID: "sub", Name: "Plan", Kind: "claude-code", Owner: "ada", LoginDir: "/x", Account: "ada@x", Slots: 1},
		}
		return nil
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	text, u, err := r.Probe(context.Background(), "ada", "box", "small",
		[]ProbeAsk{{Role: "user", Text: "the question"}})
	if err != nil || text != "the answer" || u.TokensOut != 3 {
		t.Fatalf("probe = %q, %+v, %v", text, u, err)
	}
	if _, hasTools := body["tools"]; hasTools {
		t.Fatalf("probe sent tools: %v", body)
	}
	msgs, _ := body["messages"].([]any)
	if len(msgs) != 1 {
		t.Fatalf("probe sent %d messages, want just the question (no system prompt)", len(msgs))
	}
	if _, _, err := r.Probe(context.Background(), "ben", "box", "small",
		[]ProbeAsk{{Role: "user", Text: "q"}}); err == nil {
		t.Fatal("ben probed ada's provider")
	}
	if _, _, err := r.Probe(context.Background(), "ada", "sub", "sonnet",
		[]ProbeAsk{{Role: "user", Text: "q"}}); err == nil || !strings.Contains(err.Error(), "cannot be asked bare") {
		t.Fatalf("subscription probe: %v", err)
	}
}
