package daemon

import (
	"strings"
	"testing"
	"time"

	"zmora/internal/core"
	"zmora/internal/model"
)

func rootTask(profile, project, created string, cost, child float64) core.Task {
	return core.Task{Profile: profile, State: core.StateDone, CreatedAt: created,
		Spec: core.Spec{Project: project}, Usage: core.Usage{CostUSD: cost}, ChildCost: child}
}

func TestRollupsByPersonAndProject(t *testing.T) {
	since := "2026-12-01T00:00:00Z"
	tasks := []core.Task{
		rootTask("ada", "p1", "2026-12-10T00:00:00Z", 1, 2),
		rootTask("ada", "p1", "2026-12-11T00:00:00Z", 0.5, 0),
		rootTask("ben", "", "2026-12-11T00:00:00Z", 4, 0),
		rootTask("ada", "p1", "2026-11-01T00:00:00Z", 100, 0), // before the window
		{Profile: "ada", CreatedAt: "2026-12-10T00:00:00Z", // a helper: already in its root
			Spec: core.Spec{ParentID: "t1", Project: "p1"}, Usage: core.Usage{CostUSD: 50}},
	}
	out := costRollups(tasks, since, func(string) bool { return true },
		func(core.Task) string { return "Bakery" })
	if len(out) != 3 {
		t.Fatalf("rollups %+v", out)
	}
	if out[0].Kind != "person" || out[0].Name != "ben" || out[0].ListUSD != 4 {
		t.Errorf("first %+v, want ben the person at $4", out[0])
	}
	var proj *CostRollup
	for i := range out {
		if out[i].Kind == "project" {
			proj = &out[i]
		}
	}
	if proj == nil || proj.Name != "Bakery" || proj.Tasks != 2 || proj.ListUSD != 3.5 {
		t.Errorf("project rollup %+v, want Bakery, 2 tasks, $3.50 with helpers", proj)
	}
	// Somebody else's work is not in a person's rollup.
	out = costRollups(tasks, since, func(p string) bool { return p == "ada" },
		func(core.Task) string { return "Bakery" })
	for _, r := range out {
		if r.Name == "ben" {
			t.Error("ben in ada's rollups")
		}
	}
}

func TestEstimateNeedsHistoryAndSaysFree(t *testing.T) {
	since := "2026-12-01T00:00:00Z"
	var tasks []core.Task
	for i := 0; i < 4; i++ {
		tasks = append(tasks, rootTask("ada", "", "2026-12-10T00:00:00Z", 1, 0))
	}
	if w := estimateFrom(tasks, since, func(string) bool { return true }).Words(); w != "" {
		t.Errorf("four tasks gave an estimate: %q", w)
	}
	for i := 0; i < 6; i++ {
		tasks = append(tasks, rootTask("ada", "", "2026-12-10T00:00:00Z", 0, 0))
	}
	w := estimateFrom(tasks, since, func(string) bool { return true }).Words()
	if !strings.Contains(w, "usually costs about $0.00") || !strings.Contains(w, "60% ran for free") ||
		!strings.Contains(w, "daily budget is the hard limit") {
		t.Errorf("estimate words %q", w)
	}
}

func TestBackupDueRule(t *testing.T) {
	born := time.Date(2026, 12, 30, 3, 0, 0, 0, time.UTC)
	now := born.Add(11 * time.Minute)
	if !backupDue(born, now, 7, "") {
		t.Error("no backup ever, daemon settled: not due")
	}
	if backupDue(born, born.Add(5*time.Minute), 7, "") {
		t.Error("due before the daemon settled")
	}
	if backupDue(born, now, 0, "") {
		t.Error("due with backups off")
	}
	if backupDue(born, now, 7, "2026-12-29T12:00:00Z") {
		t.Error("due again within a day of the last try")
	}
	if !backupDue(born, now, 7, "2026-12-29T03:00:00Z") {
		t.Error("not due a day after the last try (a night off must not skip)")
	}
}

// The starter catalogue ships generic: no key, read-only shapes, and a
// name whose short form fits an account id.
func TestStarterCatalogueIsGenericAndFits(t *testing.T) {
	if len(model.Starters) == 0 || len(model.PluginIdeas) == 0 {
		t.Fatal("empty starter catalogue")
	}
	for _, st := range model.Starters {
		if !strings.HasPrefix(st.Base, "https://") || !strings.HasPrefix(st.Test, "/") || st.About == "" {
			t.Errorf("starter %+v is not a provable no-key read", st)
		}
		if len(st.Name) > 24 {
			t.Errorf("starter name %q too long for an account", st.Name)
		}
	}
	words := catalogueWords()
	for _, want := range []string{"github", "connect_account", "blocked at once", "do not improvise"} {
		if !strings.Contains(words, want) {
			t.Errorf("catalogue words lack %q:\n%s", want, words)
		}
	}
}

// A swarm's timeline lines stay short enough for a phone, and queued
// helpers are not described in slot jargon.
func TestSwarmTimelineIsPlainAndShort(t *testing.T) {
	goal := strings.Repeat("a very long helper goal ", 12)
	evs := logOf(core.EvTaskDelegated, core.Delegated{Children: []core.Child{
		{ID: "c1", Goal: goal, Queued: true},
		{ID: "c2", Goal: goal},
	}}, core.EvTaskReturned, core.Returned{Results: []core.ChildResult{
		{ID: "c1", Goal: goal, State: core.StateDone, Summary: strings.Repeat("summary ", 40)},
	}})
	l := uiTimeline(evs)
	if len(l) != 2 {
		t.Fatalf("entries %d", len(l))
	}
	for _, e := range l {
		for _, link := range e.List {
			if len(link.Text) > 95 || len(link.After) > 160 {
				t.Errorf("line too long for a phone: %q / %q", link.Text, link.After)
			}
			if strings.Contains(link.After, "slot") || strings.Contains(link.After, "admitted") {
				t.Errorf("slot jargon on the timeline: %q", link.After)
			}
		}
	}
	if !strings.Contains(l[0].List[0].After, "waiting for a free place") {
		t.Errorf("queued helper says %q", l[0].List[0].After)
	}
}
