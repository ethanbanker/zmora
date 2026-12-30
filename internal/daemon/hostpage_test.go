package daemon

import (
	"context"
	"net/url"
	"strings"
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

// A failed update's reason sits at the end of the installer's output; the
// page shows the head of Text, so Text must lead with that tail — otherwise
// the owner only ever sees "That did not work" (Dec 29, twice).
func TestUpdateViewFailedShowsTheReason(t *testing.T) {
	e := &Engine{cfg: Config{DataDir: t.TempDir(), Build: core.Build{Version: "v0.2.9"}}}
	out := "downloading v0.2.12\n"
	for range 60 {
		out += "  | release notes filler that pushes the reason past the page's head\n"
	}
	out += "zmora: log is inconsistent at seq 761: not up for escalation\nupdate undone; back on v0.2.9\n"
	j := hostJob{Call: "ui-test", Action: "update_apply", By: "ada", State: "failed", RC: 1, Out: out, Noted: true}
	if err := e.saveHostJob(j); err != nil {
		t.Fatal(err)
	}
	v := e.updateView(context.Background(), true)
	if !v.Failed || len(v.Text) > 1200 || v.Text[:6] == "downlo" {
		t.Fatalf("failed view hides the reason: %+v", v)
	}
	for _, want := range []string{"seq 761", "back on v0.2.9"} {
		if !strings.Contains(v.Text, want) {
			t.Errorf("Text %q lacks %q", v.Text, want)
		}
	}
}

// Admin rights are posted like the others and start off.
func TestPostedAdminRights(t *testing.T) {
	g, err := postedRights(url.Values{"task_usd": {"1"}, "day_usd": {"5"}, "logs": {"1"}})
	if err != nil || !g.Logs || g.Settings {
		t.Fatalf("%+v %v", g, err)
	}
}
