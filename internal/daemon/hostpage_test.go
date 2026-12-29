package daemon

import (
	"context"
	"net/url"
	"testing"

	"zmora/internal/core"
)

// The Health page shows the version to everyone and the update job only to an
// owner; a finished check that found a release reads as available, not failed.
func TestUpdateView(t *testing.T) {
	e := &Engine{cfg: Config{DataDir: t.TempDir(), Build: core.Build{Version: "v0.2.3", Commit: "abc123"}}}
	if v := e.updateView(context.Background(), false); v.Version != "v0.2.3" || v.Text != "" {
		t.Fatalf("a non-owner sees %+v", v)
	}
	j := hostJob{Call: "ui-test", Action: "update_check", By: "ada", State: "failed", RC: 10, Out: "v0.2.3 is installed; v0.2.4 is out", Noted: true}
	if err := e.saveHostJob(j); err != nil {
		t.Fatal(err)
	}
	v := e.updateView(context.Background(), true)
	if !v.Available || v.Failed || v.Text == "" {
		t.Fatalf("an available update reads as %+v", v)
	}
}

// Admin rights are posted like the others and start off.
func TestPostedAdminRights(t *testing.T) {
	g, err := postedRights(url.Values{"task_usd": {"1"}, "day_usd": {"5"}, "logs": {"1"}})
	if err != nil || !g.Logs || g.Settings {
		t.Fatalf("%+v %v", g, err)
	}
}
