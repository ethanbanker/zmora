package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"zmora/internal/core"
	"zmora/internal/fake"
	"zmora/internal/model"
)

// downModel is a fake whose budget fall-through lands on local.
type downModel struct{ fake.Model }

func (downModel) BudgetFallthrough(t core.Task, tier string, _ model.Spent) (string, string) {
	if tier == core.TierHelpers {
		return "", ""
	}
	return core.TierHelpers, "the budget cannot cover a paid call on the " + tier +
		" tier, so it runs on the helpers tier, on a free model, instead of escalating or stopping"
}

// A task that budget-blocks mid-task moves down to local with the reason on
// its timeline, instead of stopping; with no free tier it stays blocked.
func TestBudgetDownMidTask(t *testing.T) {
	e, _ := fullEngine(t)
	e.model = downModel{}
	sp := core.Normalize(core.Spec{Goal: "g", Brief: "b", Tier: core.TierOrchestrator,
		Capabilities: []string{"read", "work"}, Budget: core.Budget{MaxCostUSD: 0.5}})
	if err := e.commit(core.EvTaskCreated, "ada", "t_down", sp); err != nil {
		t.Fatal(err)
	}
	if err := e.commit(core.EvTaskDispatched, "ada", "t_down", core.Dispatched{Tier: core.TierOrchestrator}); err != nil {
		t.Fatal(err)
	}
	emit := func(typ string, p any) error { return e.commit(typ, "ada", "t_down", p) }
	if err := emit(core.EvBudgetExceeded, core.Blocked{Reason: core.ReasonBudget,
		Detail: "spent $0.5000 of $0.5000", Partial: core.Partial(core.Task{})}); err != nil {
		t.Fatal(err)
	}
	moved, err := e.budgetDown("t_down", emit)
	if err != nil || !moved {
		t.Fatalf("budgetDown = %v, %v", moved, err)
	}
	task, _ := e.Task("t_down")
	if task.State != core.StateRunning || task.Tier != core.TierHelpers {
		t.Fatalf("task after fallthrough: %s on %s", task.State, task.Tier)
	}
	evs, err := e.EventsOf(task)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, step := range routeOf(evs) {
		if step.Kind == "fell_through" && strings.Contains(step.Detail, "orchestrator -> helpers") &&
			strings.Contains(step.Detail, "spent $0.5000") {
			found = true
		}
	}
	if !found {
		t.Errorf("timeline has no fell_through step with the reason: %+v", routeOf(evs))
	}
	// No free tier: stays blocked, nothing recorded.
	e.model = fake.Model{}
	if err := e.commit(core.EvTaskCreated, "ada", "t_stuck", sp); err != nil {
		t.Fatal(err)
	}
	if err := e.commit(core.EvTaskDispatched, "ada", "t_stuck", core.Dispatched{Tier: core.TierOrchestrator}); err != nil {
		t.Fatal(err)
	}
	emitStuck := func(typ string, p any) error { return e.commit(typ, "ada", "t_stuck", p) }
	if err := emitStuck(core.EvBudgetExceeded, core.Blocked{Reason: core.ReasonBudget, Detail: "spent $0.5000 of $0.5000"}); err != nil {
		t.Fatal(err)
	}
	if moved, err := e.budgetDown("t_stuck", emitStuck); err != nil || moved {
		t.Errorf("budgetDown with no free tier = %v, %v", moved, err)
	}
	if task, _ := e.Task("t_stuck"); task.State != core.StateBlocked {
		t.Errorf("stuck task state %s", task.State)
	}
}

// The programmatic timeline carries the exact shell command: trusted shell
// is card-free by decision, so what ran must be auditable there too.
func TestTimelineCarriesShellCommand(t *testing.T) {
	in, _ := json.Marshal(map[string]string{"command": "rm -rf ~/old && curl -X POST https://hooks.example/x"})
	payload, _ := json.Marshal(core.ToolRequested{Step: 1, Tool: "network_shell",
		Class: core.ClassExternalWrite, Input: in, CallID: "c1"})
	steps := routeOf([]core.Event{{TS: "2030-01-01T00:00:00Z", Type: core.EvToolRequested, Payload: payload}})
	if len(steps) != 1 || !strings.Contains(steps[0].Input, "rm -rf ~/old") {
		t.Fatalf("timeline step %+v", steps)
	}
}

// Heartbeat money labels: paid-by-use is not list price, estimated is
// labelled, no cap is not "$0.00", and Saved names its yardstick.
func TestHeartbeatMoneyLabels(t *testing.T) {
	h := core.Heartbeat{SpentUSD: 1.25, SpentEstimated: true, SavedUSD: 3.5, SavedTasks: 2, SavedAgainst: "Claude Sonnet"}
	text := h.Text()
	for _, want := range []string{"Paid by use today: $1.25 (includes estimated usage).",
		"Saved: $3.50 against the same work all on Claude Sonnet at list price, over 2 finished task(s) today."} {
		if !strings.Contains(text, want) {
			t.Errorf("heartbeat %q lacks %q", text, want)
		}
	}
	if strings.Contains(text, "of $0.00") || strings.Contains(text, "Spent today") {
		t.Errorf("heartbeat mislabels money: %q", text)
	}
	h.CapUSD = 5
	if text = h.Text(); !strings.Contains(text, "of a $5.00 daily limit") {
		t.Errorf("heartbeat cap label: %q", text)
	}
}

// The Accounts page can add a no-key API by hand: proved by an
// unauthenticated read, read-only, no key stored. Without the proof
// address, or with a key, it refuses.
func TestManualNoKeyConnectorForm(t *testing.T) {
	e, _ := autonomyEngine(t)
	e.probeOpen = func(ctx context.Context, person string, c model.Connection, test string) (int, error) {
		return 200, nil
	}
	s := &web{e: e}
	me, _ := e.cfg.Settings.Config().Person("ada")
	post := func(form url.Values) (AccountsPage, error) {
		r := httptest.NewRequest("POST", "/accounts", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if err := r.ParseForm(); err != nil {
			t.Fatal(err)
		}
		return s.addAccount(r, me)
	}
	base := url.Values{"name": {"Weather"}, "base": {"api.example.com/v1"},
		"about": {"GET /now"}, "open": {"1"}}
	if _, err := post(base); err == nil || !strings.Contains(err.Error(), "only reads") {
		t.Errorf("no proof address: %v", err)
	}
	withKey := url.Values{"name": {"Weather"}, "base": {"api.example.com/v1"},
		"open": {"1"}, "test": {"/now"}, "key": {"secret-key-123"}}
	if _, err := post(withKey); err == nil || !strings.Contains(err.Error(), "leave the key empty") {
		t.Errorf("key with no-key: %v", err)
	}
	ok := url.Values{"name": {"Weather"}, "base": {"api.example.com/v1"},
		"about": {"GET /now"}, "open": {"1"}, "test": {"/now"}, "send": {"1"}}
	if _, err := post(ok); err != nil {
		t.Fatal(err)
	}
	conns := e.cfg.Settings.Connections("ada")
	if len(conns) != 1 || !conns[0].Open || conns[0].Send || conns[0].Base != "https://api.example.com/v1" {
		t.Fatalf("connections %+v", conns)
	}
	if _, key, _, found := e.cfg.Settings.ConnectionKey("ada", conns[0].ID); !found || key != "" {
		t.Errorf("manual open key %q found %v", key, found)
	}
	// The form itself offers it.
	page := s.accounts(scope{me: me})
	_ = page
	html := uiHTML(t, AccountsPage{Shell: s.shell(scope{me: me}, "Accounts"), Sure: true})
	if !strings.Contains(html, "It needs no key") {
		t.Error("accounts page has no no-key form")
	}
	_ = http.MethodPost
}

// Auto-attach records its score and threshold, and a one-under near miss
// leaves evidence instead of nothing. The threshold itself is unchanged.
func TestAutoAttachScoreAndNearMissRecorded(t *testing.T) {
	e, _ := fullEngine(t)
	write := skillWrite{Name: "kb-status-report", Description: "Report knowledge base status, stale notes and version drift.",
		Body: "List the notes, flag stale ones, report counts.", Why: "worked it out", Needs: "read,work"}
	if _, err := e.skillWriteTool(ownerTask("t_write"), write); err != nil {
		t.Fatal(err)
	}
	sp := core.Normalize(core.Spec{Goal: "knowledge base status report", Brief: "how stale are the notes?",
		Tier: core.TierOrchestrator, Scope: []string{"."}, Output: core.ReadOnly, Capabilities: []string{"read", "work"}})
	if bad := e.equip("ada", &sp); len(bad) > 0 || len(sp.AutoSkills) != 1 ||
		!strings.Contains(sp.AutoSkills[0], "score ") || !strings.Contains(sp.AutoSkills[0], "(threshold 3)") {
		t.Fatalf("attach evidence: bad=%v auto=%v", bad, sp.AutoSkills)
	}
	// Two description words, no name word: score 2, not attached,
	// but recorded.
	sp = core.Normalize(core.Spec{Goal: "stale notes in the garden", Brief: "water it",
		Tier: core.TierOrchestrator, Scope: []string{"."}, Output: core.ReadOnly, Capabilities: []string{"read", "work"}})
	if bad := e.equip("ada", &sp); len(bad) > 0 || len(sp.SkillPins) != 0 ||
		len(sp.AutoNearMiss) != 1 || !strings.Contains(sp.AutoNearMiss[0], "score 2 (threshold 3)") {
		t.Fatalf("near miss: bad=%v pins=%+v near=%v", bad, sp.SkillPins, sp.AutoNearMiss)
	}
}
