package daemon

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"path/filepath"
	"zmora/internal/core"
	"zmora/internal/fake"
	"zmora/internal/model"
	"zmora/internal/store"
)

// Simultaneous cards are distinguishable while still collapsed: the
// summary bar carries the short batch label, not only the opened body.
func TestParallelCardSummaryCarriesBatchLabel(t *testing.T) {
	appr := &core.Approval{CallID: "c1", Tool: "web_get", Class: core.ClassExternalRead,
		Input: json.RawMessage(`{"url":"https://example.com/a"}`), ExpiresAt: "2030-03-04T10:00:00Z"}
	c1 := &core.Call{ToolRequested: core.ToolRequested{CallID: "c1", Tool: "web_get",
		Class: core.ClassExternalRead, Input: appr.Input}, State: core.CallRequested, Approval: appr}
	c2 := &core.Call{ToolRequested: core.ToolRequested{CallID: "c1b", Tool: "web_get",
		Class: core.ClassExternalRead, Input: json.RawMessage(`{"url":"https://example.com/b"}`)},
		State: core.CallRequested}
	task := core.Task{ID: "t1", Profile: "ada", State: core.StateWaiting,
		Spec:  core.Spec{Goal: "g"},
		Steps: []core.Step{{N: 1, Call: c1, Also: []*core.Call{c2}}}}
	a := uiAskOf(task, false, false)
	if a == nil || a.BatchShort != "Call 1 of 2 asked together" {
		t.Fatalf("batch short %+v", a)
	}
	// The collapsed summary (before </summary>) shows it.
	html := uiHTML(t, BoardPage{Shell: Shell{SetUp: true}, Pending: []core.Task{task}})
	_, rest, _ := strings.Cut(html, "ask-bar")
	summary, _, _ := strings.Cut(rest, "</summary>")
	if !strings.Contains(summary, "Call 1 of 2 asked together") {
		t.Fatalf("summary lacks batch label: %s", summary)
	}
	// Each card's forms are keyed by its own task and call, so answering
	// one cannot answer another.
	if !strings.Contains(html, `action="/tasks/t1/decide"`) ||
		!strings.Contains(html, `name="call_id" value="c1"`) {
		t.Fatalf("card form not keyed to its call: %s", html)
	}
}

// Heartbeat words for a knowledge base name the actual state: empty,
// missing, not_a_folder and unreadable are not lumped together.
func TestKBWarningNamesEachState(t *testing.T) {
	seen := map[string]string{}
	for _, state := range []string{"empty", "missing", "not_a_folder", "unreadable"} {
		w := kbWarning(kbView{Folder: "/kb", State: state})
		if w == "" || seen[w] != "" {
			t.Fatalf("state %s warning %q duplicates %q", state, w, seen[w])
		}
		seen[w] = state
	}
	if w := kbWarning(kbView{Folder: "/kb", State: "missing"}); !strings.Contains(w, "is missing") {
		t.Fatalf("missing warning %q", w)
	}
	if w := kbWarning(kbView{Folder: "/kb", State: "unreadable"}); !strings.Contains(w, "unreadable") ||
		strings.Contains(w, "is missing") {
		t.Fatalf("unreadable warning %q", w)
	}
	if w := kbWarning(kbView{Folder: "/kb", State: "ok"}); w != "" {
		t.Fatalf("ok warning %q", w)
	}
}

type expiryModel struct {
	fake.Model
	expires time.Time
}

func (m expiryModel) Statuses() []model.Status {
	return []model.Status{{ID: "claude", Name: "Claude", Owner: "ada", Billing: model.Subscription,
		State: "ready", Expires: m.expires.UTC().Format(time.RFC3339)}}
}

// A sign-in ending inside the warning window is flagged in platform as a
// warning (not only a date to do arithmetic on) and warned in heartbeat;
// one a month out is dated but not warned.
func TestSignInExpiryWarningFlagAndHeartbeat(t *testing.T) {
	e, _ := fullEngine(t)
	e.model = expiryModel{expires: time.Now().Add(24 * time.Hour)}
	b, _ := json.Marshal(e.platformState(context.Background(), "ada", nil))
	if !strings.Contains(string(b), `"sign_in_warning":true`) {
		t.Fatalf("platform lacks sign_in_warning: %s", b)
	}
	h, err := e.heartbeat(core.Schedule{Profile: "ada", Kind: core.RunsHeartbeat})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, w := range h.Warnings {
		found = found || strings.Contains(w, "needs a new sign-in before")
	}
	if !found {
		t.Fatalf("heartbeat lacks sign-in warning: %v", h.Warnings)
	}
	e.model = expiryModel{expires: time.Now().Add(30 * 24 * time.Hour)}
	b, _ = json.Marshal(e.platformState(context.Background(), "ada", nil))
	if strings.Contains(string(b), "sign_in_warning") ||
		!strings.Contains(string(b), `"sign_in_expires":"`) {
		t.Fatalf("far expiry should be dated, not warned: %s", b)
	}
}

// The checked-at time is when the check finished, and a result from
// another year says the year.
func TestUpdateViewCheckedAtIsFinishTime(t *testing.T) {
	e := &Engine{cfg: Config{DataDir: t.TempDir(), Build: core.Build{Version: "v0.2.14"}}}
	finished := time.Now()
	j := hostJob{Call: "ui-test", Action: "update_check", By: "ada",
		Started: finished.AddDate(0, 0, -1), Finished: finished,
		State: "done", RC: 0, Out: "up to date", Noted: true}
	if err := e.saveHostJob(j); err != nil {
		t.Fatal(err)
	}
	if v := e.updateView(context.Background(), true); v.When != "checked at "+finished.Local().Format("15:04") {
		t.Fatalf("When = %q, want finish time today", v.When)
	}
	j.Finished = finished.AddDate(-1, 0, 0)
	if err := e.saveHostJob(j); err != nil {
		t.Fatal(err)
	}
	want := "checked at " + j.Finished.Local().Format("Jan 2 2006 15:04")
	if v := e.updateView(context.Background(), true); v.When != want {
		t.Fatalf("When = %q, want %q", v.When, want)
	}
}

// Estimated metered usage is labelled in the Money-spent aggregate and
// in today's spent sums, not only under List price.
func TestEstimatedMeteredUsageInPaidAggregates(t *testing.T) {
	day := time.Now().Format("2006-01-02")
	c := uiCostView(CostsPage{Days: []CostDay{{Day: day, PaidUSD: 1, EstimatedCalls: 2, PaidEstimatedCalls: 1}}})
	if c.PaidEstimated != 1 || c.Estimated != 2 {
		t.Fatalf("ui costs estimated %+v", c)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "zmora.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	payload, _ := json.Marshal(core.ModelUsed{Tier: core.TierOrchestrator, Model: "sonnet",
		Plan:  core.Plan{Provider: "claude", Billing: "metered"},
		Usage: core.Usage{TokensIn: 4200, CostUSD: 0.01, Estimated: true}, Error: "died"})
	ev := core.Event{TS: time.Now().UTC().Format(time.RFC3339), Profile: "ada",
		Type: core.EvModelUsed, Payload: payload}
	if _, err := st.Append(ev, nil); err != nil {
		t.Fatal(err)
	}
	if est, err := st.SpentEstimated("ada"); err != nil || !est {
		t.Fatalf("SpentEstimated ada = %v, %v", est, err)
	}
	if est, err := st.SpentEstimated("ben"); err != nil || est {
		t.Fatalf("SpentEstimated ben = %v, %v", est, err)
	}
}
