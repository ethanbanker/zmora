package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"zmora/internal/core"
	"zmora/internal/fake"
	"zmora/internal/model"
)

// fullEngine is an engine with ada the owner (a knowledge base, a provider
// mislabelled metered, a chain naming it), ben not, and seats of each kind.
func fullEngine(t *testing.T) (*Engine, string) {
	t.Helper()
	r, d := settings(t)
	kb := filepath.Join(d, "kb")
	if err := os.MkdirAll(kb, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(kb, "log.md"), []byte("# log\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := r.Update(func(c *model.Config) error {
		c.People[0].TokenHash = "ada-token-hash-secret"
		c.People[0].Notes = &model.Notes{Folder: kb, Changelog: "log.md", Private: []string{"diary"}}
		c.People[0].Persona = "ada persona secret"
		c.Providers = []model.Provider{{ID: "any-other-api", Name: "Side", Kind: "compatible",
			Owner: "ada", Billing: model.Metered, URL: "http://127.0.0.1:8081", Slots: 2}}
		c.Chains = map[string]map[string]model.Chain{"ada": {"title": {OnFallback: model.Tell, Steps: []model.Step{
			{Provider: "any-other-api", Model: "side", Context: 8192}}}}}
		c.DailyUSD = map[string]float64{"ada": 5}
		return nil
	}, map[string]string{"any-other-api": "provider-key-secret"})
	if err != nil {
		t.Fatal(err)
	}
	e, err := Open(Config{DataDir: filepath.Join(d, "data"), Settings: r,
		Build: core.Build{Version: "v0.2.8"}}, fake.Model{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.Close)
	e.schedules["s1"] = core.Schedule{ID: "s1", Profile: "ada", Name: "nightly", Cron: "0 3 * * *",
		Kind: core.RunsTask, Enabled: true, Brief: json.RawMessage(`{"goal":"secret brief"}`)}
	return e, d
}

func seatKey(id, person, name string, g Rights) APIKey {
	return APIKey{ID: id, Person: person, Name: name, Hash: "hash-secret-" + id,
		Link: "link-secret-" + id, LinkEnds: "2027-01-01T00:00:00Z", Agent: &g}
}

func TestFullObservability(t *testing.T) {
	e, _ := fullEngine(t)
	full := seatKey("f10001", "ada", "muse", Rights{Full: true, TaskUSD: 1, DayUSD: 5})
	plain := seatKey("p10001", "ada", "other", Rights{Files: true, TaskUSD: 1, DayUSD: 5})
	e.agentsAll = func() []APIKey { return []APIKey{full, plain} }

	out := e.observabilityOf()
	if len(out.People) != 2 || len(out.Seats) != 2 || len(out.Schedules) != 1 ||
		len(out.KnowledgeBases) != 1 || len(out.Disk) == 0 {
		t.Fatalf("observability %+v", out)
	}
	ada := out.People[0]
	if !ada.Owner || ada.DailyUSD == nil || *ada.DailyUSD != 5 || len(ada.Seats) != 2 {
		t.Fatalf("ada %+v", ada)
	}
	if ada.Notes == nil || !ada.Notes.Exists || !ada.Notes.IsDir || !ada.Notes.Readable || ada.Notes.Private != 1 {
		t.Fatalf("knowledge base %+v", ada.Notes)
	}
	if out.Schedules[0].Name != "nightly" || out.Schedules[0].Person != "ada" {
		t.Fatalf("schedule %+v", out.Schedules[0])
	}
	if out.Disk[0].TotalBytes <= 0 || out.Disk[0].AvailBytes < 0 {
		t.Fatalf("disk %+v", out.Disk[0])
	}
	var muse seatView
	for _, s := range out.Seats {
		if s.Name == "muse" {
			muse = s
		}
	}
	if !muse.Rights.Full || !muse.Rights.Settings || muse.Rights.TaskUSD != 1 || muse.Rights.DayUSD != 5 {
		t.Fatalf("full seat rights %+v", muse.Rights)
	}
	b, _ := json.Marshal(out)
	for _, secret := range []string{"secret", "diary", "persona"} {
		if strings.Contains(string(b), secret) {
			t.Fatalf("observability leaks %q: %s", secret, b)
		}
	}

	// The endpoint: full seat yes, plain seat no, a non-owner's full seat no,
	// and revoking Full revokes it on the next request.
	s := &web{e: e}
	mux := http.NewServeMux()
	s.observabilityRoute(mux)
	get := func(k APIKey) int {
		r := httptest.NewRequest("GET", "/api/v1/admin/observability", nil)
		r = r.WithContext(context.WithValue(r.Context(), keyKey{}, k))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w.Code
	}
	if code := get(full); code != 200 {
		t.Fatalf("full seat: %d", code)
	}
	if code := get(plain); code != 403 {
		t.Fatalf("plain seat: %d", code)
	}
	if code := get(seatKey("f20001", "ben", "bens", Rights{Full: true, TaskUSD: 1, DayUSD: 5})); code != 403 {
		t.Fatalf("non-owner full seat: %d", code)
	}
	revoked := full
	g := Rights{Files: true, TaskUSD: 1, DayUSD: 5}
	revoked.Agent = &g
	if code := get(revoked); code != 403 {
		t.Fatalf("revoked full seat: %d", code)
	}
	// Platform carries it for a full seat only.
	if _, ok := e.platformState(context.Background(), "ada", &full)["observability"]; !ok {
		t.Fatal("platform has no observability for a full seat")
	}
	if _, ok := e.platformState(context.Background(), "ada", &plain)["observability"]; ok {
		t.Fatal("platform gives observability to a plain seat")
	}
}

// A settings (or full) seat edits a provider in place: the billing label
// flips, the id and the chains naming it survive, the key stays, and nobody
// edits another person's provider.
func TestSeatEditsProviderInPlace(t *testing.T) {
	e, _ := fullEngine(t)
	s := &web{e: e}
	mux := http.NewServeMux()
	s.adminRoutes(mux)
	post := func(k APIKey, id, body string) (int, string) {
		r := httptest.NewRequest("POST", "/api/v1/admin/settings/providers/"+id, strings.NewReader(body))
		r = r.WithContext(context.WithValue(r.Context(), keyKey{}, k))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	settingsSeat := seatKey("s10001", "ada", "settings", Rights{Settings: true, TaskUSD: 1, DayUSD: 5})
	plain := seatKey("p10001", "ada", "other", Rights{Files: true, TaskUSD: 1, DayUSD: 5})
	// Only the billing field, as a seat flipping a label would send.
	flip := `{"form":{"billing":["free"]}}`
	if code, body := post(plain, "any-other-api", flip); code != 403 {
		t.Fatalf("plain seat edited a provider: %d %s", code, body)
	}
	code, body := post(settingsSeat, "any-other-api", flip)
	if code != 200 {
		t.Fatalf("settings seat flip: %d %s", code, body)
	}
	if strings.Contains(body, "secret") {
		t.Fatalf("edit answer leaks: %s", body)
	}
	cfg := e.cfg.Settings.Config()
	p, ok := cfg.Provider("any-other-api")
	if !ok || p.Bills() != model.Free || p.Owner != "ada" || p.Name != "Side" || p.URL != "http://127.0.0.1:8081" {
		t.Fatalf("provider after flip %+v", p)
	}
	if !e.cfg.Settings.HasKey("any-other-api") {
		t.Fatal("the stored key did not survive the edit")
	}
	if steps := cfg.Chains["ada"]["title"].Steps; len(steps) != 1 || steps[0].Provider != "any-other-api" {
		t.Fatalf("chain after flip %+v", steps)
	}
	// Another person's provider is not theirs to edit, settings seat or not.
	bens := seatKey("s20001", "ben", "bens", Rights{Settings: true, TaskUSD: 1, DayUSD: 5})
	if code, body := post(bens, "any-other-api", `{"form":{"billing":["metered"]}}`); code == 200 {
		t.Fatalf("edited another person's provider: %d %s", code, body)
	}
	if p, _ := e.cfg.Settings.Config().Provider("any-other-api"); p.Bills() != model.Free {
		t.Fatalf("billing changed by another person: %+v", p)
	}
	// The browser's own form values work too.
	ada, _ := cfg.Person("ada")
	if _, err := e.editProvider(ada, "any-other-api", url.Values{"field:billing": {byUse}}); err != nil {
		t.Fatal(err)
	}
	if p, _ := e.cfg.Settings.Config().Provider("any-other-api"); p.Bills() != model.Metered {
		t.Fatalf("billing after form flip %+v", p)
	}
}

// The record line under a retried task: version, routes and cost from the
// timeline at completion, helpers included.
func TestRecordLineFromTimeline(t *testing.T) {
	e, _ := fullEngine(t)
	// Seed both tasks in the log, then play the parent's block and retry.
	for _, id := range []string{"t1", "t2"} {
		if err := e.commit(core.EvTaskCreated, "ada", id, core.Spec{Goal: "g", Brief: "b"}); err != nil {
			t.Fatal(err)
		}
		if err := e.commit(core.EvTaskDispatched, "ada", id, core.Dispatched{Tier: core.TierOrchestrator}); err != nil {
			t.Fatal(err)
		}
	}
	modelStep := func(id string, step int, provider, modelName string, cost float64) {
		if err := e.commit(core.EvModelRequested, "ada", id, core.ModelRequested{Step: step, Attempt: 1,
			Tier: core.TierOrchestrator, Model: modelName, Plan: core.Plan{Provider: provider, Billing: "free"}}); err != nil {
			t.Fatal(err)
		}
		if err := e.commit(core.EvModelResponded, "ada", id, core.ModelResponded{Step: step, Attempt: 1,
			Model: modelName, Action: core.Action{Kind: core.ActTool, Tool: "shell"},
			Usage: core.Usage{CostUSD: cost}}); err != nil {
			t.Fatal(err)
		}
	}
	modelStep("t2", 1, "steam", "qwen4-caldera", 0)
	modelStep("t1", 1, "claude", "sonnet", 0.154)
	if err := e.commit(core.EvTaskBlocked, "ada", "t1", core.Blocked{Reason: core.ReasonGate, Detail: "mount"}); err != nil {
		t.Fatal(err)
	}
	now, _ := e.Task("t1")
	now.Usage.CostUSD, now.ChildCost = 0.154, 0
	now.Steps = append(now.Steps, core.Step{N: 2, Children: []core.Child{{ID: "t2"}}})
	line := e.recordLine(now)
	for _, want := range []string{"v0.2.8", "claude/sonnet", "steam/qwen4-caldera", "$0.154", "approval cards asked: 0"} {
		if !strings.Contains(line, want) {
			t.Fatalf("record line %q lacks %q", line, want)
		}
	}
	// A task that never blocked gets no line.
	kid, _ := e.Task("t2")
	if line := e.recordLine(kid); line != "" {
		t.Fatalf("unblocked task got a record line %q", line)
	}
	// finishWords appends it once, and a failed rewrite completes with the
	// deterministic record instead of blocking.
	done := e.finishWords(now, core.Emit{Type: core.EvTaskCompleted,
		Payload: core.Completed{Summary: "done", Evidence: json.RawMessage(`"x"`)}})
	if p := done.Payload.(core.Completed); !strings.Contains(p.Summary, "v0.2.8") {
		t.Fatalf("summary %q", p.Summary)
	}
}

type expiringModel struct{ fake.Model }

func (expiringModel) Statuses() []model.Status {
	return []model.Status{{ID: "claude", Name: "Claude", Owner: "ada", Billing: model.Subscription,
		State: "ready", Expires: "2027-01-28T12:00:00Z"}}
}

// A sign-in's end date is visible in platform and host_status long before
// the 72-hour warning, so it can be planned for.
func TestSignInExpirySurfaced(t *testing.T) {
	e, _ := fullEngine(t)
	e.model = expiringModel{}
	b, _ := json.Marshal(e.platformState(context.Background(), "ada", nil))
	if !strings.Contains(string(b), `"sign_in_expires":"2027-01-28T12:00:00Z"`) {
		t.Fatalf("platform lacks sign_in_expires: %s", b)
	}
	text, err := e.hostStatus(context.Background(), "ada")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "sign-in ends Jan 28 2027") {
		t.Fatalf("host_status lacks the expiry date:\n%s", text)
	}
}
