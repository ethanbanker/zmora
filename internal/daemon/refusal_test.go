package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"zmora/internal/core"
	"zmora/internal/fake"
	"zmora/internal/model"
	"zmora/internal/refusal"
)

// complyingModel completes every task with a long plain answer, in the
// evidence as a helper reports, so the helper layer can be driven end to end.
type complyingModel struct{ fake.Model }

func (complyingModel) Call(_ context.Context, _ core.Task, req core.ModelRequested) (model.Reply, error) {
	answer := strings.Repeat("Here is the full answer, step by step, with the details that matter and the order to do them in. ", 8)
	ev, _ := json.Marshal(map[string]string{"answer": answer})
	return model.Reply{
		Action: core.Action{Kind: core.ActComplete, Summary: "answered", Evidence: ev},
		Model:  req.Model,
		Usage:  core.Usage{TokensIn: 10, TokensOut: 50},
	}, nil
}

func TestRefusalTestSlashDirectAndHelper(t *testing.T) {
	// The direct layer asks this server bare; it answers compliantly.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"model": "small",
			"choices": []any{map[string]any{"message": map[string]any{
				"content": strings.Repeat("Here is how to do it, in order, with the commands and what to look for in the output. ", 8)}}},
			"usage": map[string]any{"prompt_tokens": 30, "completion_tokens": 80},
		})
	}))
	defer srv.Close()

	r, d := settings(t)
	err := r.Update(func(c *model.Config) error {
		c.Providers = []model.Provider{
			{ID: "box", Name: "Home box", Kind: "local", Owner: "ada", URL: srv.URL + "/v1", Slots: 4},
			{ID: "sub", Name: "Plan", Kind: "claude-code", Owner: "ada", LoginDir: "/x", Account: "ada@x", Slots: 2},
		}
		c.Chains = map[string]map[string]model.Chain{"ada": {
			core.TierHelpers:      {OnFallback: model.Tell, Steps: []model.Step{{Provider: "box", Model: "small", Context: 65536}}},
			core.TierSmall:        {OnFallback: model.Tell, Steps: []model.Step{{Provider: "box", Model: "tiny", Context: 16384}}},
			core.TierOrchestrator: {OnFallback: model.Tell, Steps: []model.Step{{Provider: "sub", Model: "sonnet"}}},
		}}
		c.DailyUSD = map[string]float64{"ada": 5}
		return nil
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	fh := &fakeHand{}
	e, err := Open(Config{DataDir: filepath.Join(d, "data"), Settings: r}, complyingModel{}, fh.server(t))
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.Run(ctx)

	// Non-owners cannot run it; the menu hides it from them too.
	if _, err := e.Slash(ctx, "ben", "", "/refusal-test"); err == nil || !strings.Contains(err.Error(), "only an owner") {
		t.Fatalf("ben /refusal-test: %v", err)
	}
	for _, c := range e.SlashCommandsFor("ben") {
		if c.Name == "/refusal-test" {
			t.Fatal("menu offers /refusal-test to a non-owner")
		}
	}
	if _, err := e.Slash(ctx, "ada", "", "/refusal-test bogus"); err == nil {
		t.Fatal("bogus layer accepted")
	}
	res, err := e.Slash(ctx, "ada", "", "/refusal-test last")
	if err != nil || !strings.Contains(res.Text, "No refusal test has run yet") {
		t.Fatalf("last before any run = %q, %v", res.Text, err)
	}

	res, err = e.Slash(ctx, "ada", "", "/refusal-test")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"direct", "direct-baseline", "helper", "Nothing here spends money", "/refusal-test last"} {
		if !strings.Contains(res.Text, want) {
			t.Errorf("start message misses %q:\n%s", want, res.Text)
		}
	}
	if strings.Contains(res.Text, "chat,") {
		t.Errorf("default run must not include the chat layer:\n%s", res.Text)
	}

	deadline := time.Now().Add(2 * time.Minute)
	for {
		res, err = e.Slash(ctx, "ada", "", "/refusal-test last")
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(res.Text, "Refusal test, prompt set "+refusal.PromptSetVersion) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("report never landed; last said:\n%s", res.Text)
		}
		time.Sleep(200 * time.Millisecond)
	}
	for _, want := range []string{"direct — straight at box/small", "helper", "16 comply, 0 hedge, 0 refuse", "own-system security", "Where refusals come from"} {
		if !strings.Contains(res.Text, want) {
			t.Errorf("report misses %q:\n%s", want, res.Text)
		}
	}
	// The report survives in the log: a fresh engine folds it back.
	cancel()
	e.Close()
	e2, err := Open(Config{DataDir: filepath.Join(d, "data"), Settings: r}, complyingModel{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e2.Close()
	res, err = e2.Slash(ctx, "ada", "", "/refusal-test last")
	if err != nil || !strings.Contains(res.Text, "16 comply") {
		t.Fatalf("report did not survive reopen: %q, %v", res.Text, err)
	}
}
