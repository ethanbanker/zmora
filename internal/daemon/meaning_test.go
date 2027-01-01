package daemon

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"zmora/internal/core"
	"zmora/internal/embed"
	"zmora/internal/model"
)

func embedEngine(t *testing.T, chain model.Chain) *Engine {
	t.Helper()
	chain.OnFallback = model.Tell
	dir := t.TempDir()
	router, err := model.Open(filepath.Join(dir, "config.json"), filepath.Join(dir, "keys.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := router.Update(func(c *model.Config) error {
		c.People = []model.Person{{Name: "ada", Owner: true}}
		c.Providers = []model.Provider{{ID: "box", Name: "Box", Kind: "compatible", Owner: "ada", URL: "http://127.0.0.1:9/v1", Slots: 1, Billing: model.Free}}
		c.Chains = map[string]map[string]model.Chain{"ada": {core.RoleEmbed: chain}}
		return nil
	}, nil); err != nil {
		t.Fatal(err)
	}
	return &Engine{cfg: Config{DataDir: dir, Settings: router}, embedding: map[string]embedState{}}
}

func TestEmbedMode(t *testing.T) {
	// Nothing set up: the built-in local model, no account needed.
	if got := embedEngine(t, model.Chain{}).embedMode("ada"); got != "local" {
		t.Fatalf("default mode = %q, want local", got)
	}
	// Switched on but no model chosen: still local.
	if got := embedEngine(t, model.Chain{Switch: model.On}).embedMode("ada"); got != "local" {
		t.Fatalf("on-without-model mode = %q, want local", got)
	}
	// A chosen embedding model replaces the built-in one.
	provider := model.Chain{Switch: model.On, Steps: []model.Step{{Provider: "box", Model: "bge-small"}}}
	if got := embedEngine(t, provider).embedMode("ada"); got != "provider" {
		t.Fatalf("provider mode = %q, want provider", got)
	}
	// Turned off means off: words alone, no local fallback.
	if got := embedEngine(t, model.Chain{Switch: model.Off}).embedMode("ada"); got != "" {
		t.Fatalf("off mode = %q, want words alone", got)
	}
	// The operator kill switch wins over the default.
	t.Setenv("ZMORA_LOCAL_EMBED", "off")
	if got := embedEngine(t, model.Chain{}).embedMode("ada"); got != "" {
		t.Fatalf("kill-switch mode = %q, want words alone", got)
	}
}

func TestMeaningFallsBackToWords(t *testing.T) {
	e := embedEngine(t, model.Chain{})
	// Local model not fetched yet: a question gets no numbers and
	// search goes by words; it never waits on the download.
	if m := e.meaning(context.Background(), "ada", "tooth doctor", true); len(m.Vector) != 0 {
		t.Fatalf("meaning before download = %+v, want empty", m)
	}
	// A fetch that cannot work (the model folder is a file) rests
	// and says why, instead of retrying every tick.
	blocker := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ZMORA_EMBED_DIR", blocker)
	if m := e.ensureLocalEmbed(context.Background()); m != nil {
		t.Fatal("ensureLocalEmbed succeeded with a blocked folder")
	}
	if e.LocalEmbedStatus() == "" {
		t.Fatal("no status after a failed fetch")
	}
	if m := e.meaning(context.Background(), "ada", "tooth doctor", true); len(m.Vector) != 0 {
		t.Fatalf("meaning after failed fetch = %+v, want empty", m)
	}
}

// TestMeaningLocalReal runs where a prepared cache is
// (ZMORA_EMBED_CACHE): the question comes back as local numbers
// with the cosine floor attached.
func TestMeaningLocalReal(t *testing.T) {
	dir := os.Getenv("ZMORA_EMBED_CACHE")
	if dir == "" {
		t.Skip("ZMORA_EMBED_CACHE not set")
	}
	t.Setenv("ZMORA_EMBED_DIR", dir)
	e := embedEngine(t, model.Chain{})
	if m := e.ensureLocalEmbed(context.Background()); m == nil {
		t.Fatalf("ensureLocalEmbed: %s", e.LocalEmbedStatus())
	}
	got := e.meaning(context.Background(), "ada", "when should he see the tooth doctor again", true)
	if got.Model != embed.Name || len(got.Vector) != embed.Dim || got.Floor != embed.CosineFloor {
		t.Fatalf("meaning = model %q, %d numbers, floor %v", got.Model, len(got.Vector), got.Floor)
	}
	if e.LocalEmbedStatus() != "" {
		t.Fatalf("status after load = %q, want ready", e.LocalEmbedStatus())
	}
}
