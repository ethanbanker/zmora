package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"zmora/internal/core"
	"zmora/internal/store"
)

func TestWeekText(t *testing.T) {
	row := func(day, who, billing string, calls, tokens int, usd float64) store.CostRow {
		return store.CostRow{Day: day, Profile: who, Billing: billing, Calls: calls, TokensIn: tokens, CostUSD: usd}
	}
	rows := []store.CostRow{row("2030-03-03", "ada", "metered", 9, 9000, 9), row("2030-03-04", "ada", "free", 2, 750, 0), row("2030-03-10", "ada", "metered", 1, 250, 0.5),
		row("2030-03-05", "ada", "subscription", 1, 0, 7), row("2030-03-06", "ben", "metered", 5, 500, 5), row("2030-03-11", "ada", "metered", 7, 700, 7)}
	if got, want := weekText(rows, "ada", "2030-03-04", "2030-03-11"), "Last week: 4 model calls, 75% of the tokens on providers that cost nothing, $0.50 paid by use."; got != want {
		t.Errorf("%s", got)
	}
	if got := weekText(rows, "cleo", "2030-03-04", "2030-03-11"); got != "Last week: no model was used." {
		t.Error(got)
	}
}

// A heartbeat says a thing once, reminds after a day, and speaks up for new ones.
func TestHeartbeatSaysThingsOnce(t *testing.T) {
	at := time.Date(2030, 3, 4, 9, 0, 0, 0, time.UTC)
	last := core.Heartbeat{}
	for i, x := range []struct {
		after time.Duration
		needs []string
		quiet bool
	}{{0, []string{"x"}, false}, {5, []string{"x"}, true}, {5, []string{"x", "y"}, false}, {5, []string{"y"}, true}, // x was dealt with
		{16, []string{"y"}, false}, {1, nil, true}, {1, []string{"y"}, false}} {
		at = at.Add(x.after * time.Hour)
		if last = since(last, core.Heartbeat{Decisions: len(x.needs), Needs: x.needs}, at); last.Quiet() != x.quiet {
			t.Errorf("%d: quiet is %v: %+v", i, last.Quiet(), last)
		}
	}
	if (core.Heartbeat{Week: "Last week: nothing"}).Quiet() {
		t.Error("the week was not told")
	}
}

// A knowledge base folder that is gone (its mount did not come up) is a
// heartbeat warning, so it is heard about before a task needs a note.
func TestHeartbeatWarnsWhenKnowledgeBaseMissing(t *testing.T) {
	e, d := fullEngine(t)
	h, err := e.heartbeat(core.Schedule{Profile: "ada", Kind: core.RunsHeartbeat})
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range h.Warnings {
		if strings.Contains(w, "knowledge base") {
			t.Fatalf("warned while the folder is there: %v", h.Warnings)
		}
	}
	if err := os.RemoveAll(filepath.Join(d, "kb")); err != nil {
		t.Fatal(err)
	}
	h, err = e.heartbeat(core.Schedule{Profile: "ada", Kind: core.RunsHeartbeat})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, w := range h.Warnings {
		found = found || strings.Contains(w, "knowledge base folder")
	}
	if !found {
		t.Fatalf("no knowledge base warning: %v", h.Warnings)
	}
	// An empty folder standing where the mount should be warns too, in
	// its own words: it is not missing, and it is not fine.
	if err := os.MkdirAll(filepath.Join(d, "kb"), 0o755); err != nil {
		t.Fatal(err)
	}
	h, err = e.heartbeat(core.Schedule{Profile: "ada", Kind: core.RunsHeartbeat})
	if err != nil {
		t.Fatal(err)
	}
	found = false
	for _, w := range h.Warnings {
		found = found || strings.Contains(w, "is empty")
	}
	if !found {
		t.Fatalf("no empty knowledge base warning: %v", h.Warnings)
	}
}
