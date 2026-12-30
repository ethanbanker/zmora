package daemon

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"zmora/internal/core"
	"zmora/internal/fake"
	"zmora/internal/model"
)

// slashEngine: ada owns a local server and a subscription, ben owns nothing.
func slashEngine(t *testing.T) (*Engine, string, *model.Router) {
	t.Helper()
	r, d := settings(t)
	err := r.Update(func(c *model.Config) error {
		c.Providers = []model.Provider{
			{ID: "box", Name: "Home box", Kind: "local", Owner: "ada", URL: "http://127.0.0.1:8080/v1", Slots: 4},
			{ID: "sub", Name: "Plan", Kind: "claude-code", Owner: "ada", LoginDir: "/x", Account: "ada@x", Slots: 2},
			{ID: "api", Name: "Metered", Kind: "openai", Owner: "ada", Slots: 1},
		}
		c.Chains = map[string]map[string]model.Chain{"ada": {
			core.TierOrchestrator: {OnFallback: model.Tell, Steps: []model.Step{{Provider: "sub", Model: "sonnet"}, {Provider: "box", Model: "small"}}},
			core.TierHelpers:      {OnFallback: model.Tell, Steps: []model.Step{{Provider: "box", Model: "small", Context: 65536}}},
		}}
		c.DailyUSD = map[string]float64{"ada": 5}
		return nil
	}, map[string]string{"api": "k"})
	if err != nil {
		t.Fatal(err)
	}
	e, err := Open(Config{DataDir: filepath.Join(d, "data"), Settings: r}, fake.Model{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return e, d, r
}

func TestSlashMenuFilteringAndPermissions(t *testing.T) {
	e, _, _ := slashEngine(t)
	defer e.Close()
	ada := e.SlashCommandsFor("ada")
	ben := e.SlashCommandsFor("ben")
	has := func(cmds []SlashCommand, name string) bool {
		for _, c := range cmds {
			if c.Name == name {
				return true
			}
		}
		return false
	}
	if !has(ada, "/yolo") || has(ben, "/yolo") {
		t.Fatal("YOLO must be offered to owners only")
	}
	for _, want := range []string{"/models", "/model", "/local", "/deep", "/helpers", "/small", "/swarm", "/approve", "/budget",
		"/memory", "/kb", "/skills", "/plugins", "/connectors", "/status", "/timeline", "/stop", "/new", "/help"} {
		if !has(ada, want) {
			t.Errorf("menu misses %s", want)
		}
	}
	got := FilterSlash(ada, "mo")
	if len(got) < 2 || got[0].Name != "/models" || got[1].Name != "/model" {
		t.Fatalf("filter mo = %v, want /models then /model first", got)
	}
	if got := FilterSlash(ada, ""); len(got) != len(ada) {
		t.Fatalf("empty filter = %d, want all %d", len(got), len(ada))
	}
	if got := FilterSlash(ada, "zzz"); len(got) != 0 {
		t.Fatalf("filter zzz = %v, want none", got)
	}
	// The command itself refuses a non-owner even typed out.
	if _, err := e.Slash(context.Background(), "ben", "", "/yolo on"); err == nil ||
		!strings.Contains(err.Error(), "only an owner") {
		t.Fatalf("ben /yolo on: %v", err)
	}
	if _, err := e.Slash(context.Background(), "ada", "", "/nope"); err == nil {
		t.Fatal("unknown command accepted")
	}
}

func TestSlashLockPersistsAndStampsTasks(t *testing.T) {
	e, d, r := slashEngine(t)
	ctx := context.Background()

	res, err := e.Slash(ctx, "ada", "", "/models")
	if err != nil || !strings.Contains(res.Text, "box/small") || !strings.Contains(res.Text, "local") ||
		!strings.Contains(res.Text, "sub/sonnet") || !strings.Contains(res.Text, "subscription") {
		t.Fatalf("/models = %q, %v", res.Text, err)
	}
	// ben may use none of ada's providers: nothing is offered.
	if models := e.AvailableModels("ben"); len(models) != 0 {
		t.Fatalf("ben sees %v", models)
	}
	// Lock by name before the chat exists; it waits for the next chat.
	res, err = e.Slash(ctx, "ada", "", "/model box/small")
	if err != nil || !strings.Contains(res.Text, "Locked to Home box / small") {
		t.Fatalf("lock = %q, %v", res.Text, err)
	}
	if p := e.ChatPrefsOf("ada", ""); p.Provider != "box" || p.Model != "small" {
		t.Fatalf("pending prefs = %+v", p)
	}
	root, err := e.Say(ctx, "ada", "", "", "hello there", allMay)
	if err != nil {
		t.Fatal(err)
	}
	task, ok := e.Task(root)
	if !ok || task.Spec.LockedProvider != "box" || task.Spec.LockedModel != "small" {
		t.Fatalf("task spec lock = %+v", task.Spec)
	}
	if p := e.ChatPrefsOf("ada", root); p.Provider != "box" {
		t.Fatalf("chat prefs after first message = %+v", p)
	}
	if p := e.ChatPrefsOf("ada", ""); !p.empty() {
		t.Fatalf("pending prefs not moved: %+v", p)
	}
	// The timeline records the locked route.
	evs, err := e.EventsOf(task)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, s := range routeOf(evs) {
		if s.Kind == "locked" && s.Provider == "box" && s.Model == "small" {
			found = true
		}
	}
	if !found {
		t.Fatal("timeline has no locked step")
	}
	// Ambiguous and unknown names refuse without changing the lock.
	if _, err := e.Slash(ctx, "ada", root, "/model s"); err == nil {
		t.Fatal("ambiguous /model s accepted")
	}
	if _, err := e.Slash(ctx, "ada", root, "/model nope/none"); err == nil {
		t.Fatal("unknown model accepted")
	}
	if p := e.ChatPrefsOf("ada", root); p.Provider != "box" {
		t.Fatalf("lock changed by a refused command: %+v", p)
	}

	// Restart: the lock survives in the log.
	e.Close()
	e2, err := Open(Config{DataDir: filepath.Join(d, "data"), Settings: r}, fake.Model{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e2.Close()
	if p := e2.ChatPrefsOf("ada", root); p.Provider != "box" || p.Model != "small" {
		t.Fatalf("lock after restart = %+v", p)
	}
	res, err = e2.Slash(ctx, "ada", root, "/model auto")
	if err != nil || !strings.Contains(res.Text, "Unlocked") {
		t.Fatalf("unlock = %q, %v", res.Text, err)
	}
	if p := e2.ChatPrefsOf("ada", root); p.Provider != "" {
		t.Fatalf("still locked after /model auto: %+v", p)
	}
}

func TestSlashChatChoices(t *testing.T) {
	e, _, _ := slashEngine(t)
	defer e.Close()
	ctx := context.Background()
	must := func(text string) SlashResult {
		t.Helper()
		res, err := e.Slash(ctx, "ada", "", text)
		if err != nil {
			t.Fatalf("%s: %v", text, err)
		}
		return res
	}
	if res := must("/local on"); !strings.Contains(res.Text, "Local only is on") {
		t.Fatal(res.Text)
	}
	if res := must("/budget 2"); !strings.Contains(res.Text, "$2") {
		t.Fatal(res.Text)
	}
	if res := must("/budget"); !strings.Contains(res.Text, "at most $2 a task") || !strings.Contains(res.Text, "daily budget") {
		t.Fatal(res.Text)
	}
	// /swarm with words runs them as the message, helpers stamped.
	res := must("/swarm 4 check the files")
	if res.Say != "check the files" {
		t.Fatalf("swarm say = %q", res.Say)
	}
	root, err := e.Say(ctx, "ada", "", "", res.Say, allMay)
	if err != nil {
		t.Fatal(err)
	}
	task, _ := e.Task(root)
	if task.Spec.Tier != core.TierOrchestrator || !task.Spec.IsLead() || task.Spec.SwarmHelpers != 4 ||
		!task.Spec.LocalOnly || task.Spec.Budget.MaxCostUSD != 2 || !task.Spec.Budget.ExplicitCost {
		t.Fatalf("swarm task spec = tier %q helpers %d local %v budget %+v",
			task.Spec.Tier, task.Spec.SwarmHelpers, task.Spec.LocalOnly, task.Spec.Budget)
	}
	if p := e.ChatPrefsOf("ada", root); p.SwarmNext != 0 || !p.LocalOnly || p.BudgetUSD != 2 {
		t.Fatalf("prefs after swarm spent = %+v", p)
	}
	if res := must("/deep"); !strings.Contains(res.Text, "thinks harder") {
		t.Fatal(res.Text)
	}
	// /helpers and /small pin the next message to that tier; /light is
	// the small tier's old name and still works. Each is one-shot.
	for cmd, want := range map[string]string{"/helpers": core.TierHelpers, "/small": core.TierSmall, "/light": core.TierSmall} {
		res := must(cmd + " count the files")
		if res.Say != "count the files" {
			t.Fatalf("%s say = %q", cmd, res.Say)
		}
		if p := e.ChatPrefsOf("ada", ""); p.TierNext != want || p.DeepNext {
			t.Fatalf("%s prefs = %+v, want tier_next %q", cmd, p, want)
		}
		id, err := e.Say(ctx, "ada", "", "", res.Say, allMay)
		if err != nil {
			t.Fatal(err)
		}
		task, _ := e.Task(id)
		if task.Spec.Tier != want {
			t.Fatalf("%s task tier = %q, want %q", cmd, task.Spec.Tier, want)
		}
		if p := e.ChatPrefsOf("ada", id); p.TierNext != "" {
			t.Fatalf("%s pin not spent: %+v", cmd, p)
		}
	}
	if res := must("/helpers"); !strings.Contains(res.Text, "helpers tier") {
		t.Fatal(res.Text)
	}
	must("/deep") // a later one-shot replaces the pin
	if p := e.ChatPrefsOf("ada", ""); p.TierNext != "" || !p.DeepNext {
		t.Fatalf("deep after helpers prefs = %+v", p)
	}
	if res := must("/status"); !strings.Contains(res.Text, "Providers you may use") {
		t.Fatal(res.Text)
	}
	if res := must("/help"); !strings.Contains(res.Text, "/models") || !strings.Contains(res.Text, "/swarm") {
		t.Fatal(res.Text)
	}
	if res := must("/new"); res.Go != "/" {
		t.Fatalf("/new = %+v", res)
	}
	if res := must("/connectors"); !strings.Contains(res.Text, "No accounts") {
		t.Fatal(res.Text)
	}
	if _, err := e.Slash(ctx, "ada", "", "/kb anything"); err == nil {
		t.Fatal("/kb without a knowledge base should say so")
	}
	// Memory: remember a fact, then find it.
	if res := must("/memory remember the deploy target is the blue box"); !strings.Contains(res.Text, "Remembered") {
		t.Fatal(res.Text)
	}
	if res := must("/memory deploy target"); !strings.Contains(res.Text, "blue box") {
		t.Fatalf("/memory search = %q", res.Text)
	}
}

// The composer carries the menu data and the lock line with its unlock.
func TestSlashComposerRendersMenuAndLock(t *testing.T) {
	e, _, _ := slashEngine(t)
	defer e.Close()
	if _, err := e.Slash(context.Background(), "ada", "", "/model box/small"); err != nil {
		t.Fatal(err)
	}
	prefs := e.ChatPrefsOf("ada", "")
	models := e.AvailableModels("ada")
	for i := range models {
		models[i].Locked = models[i].Provider == prefs.Provider && models[i].Model == prefs.Model
	}
	book := string(SlashBookJSON(e.SlashCommandsFor("ada"), models))
	if !strings.Contains(book, "/models") || !strings.Contains(book, "small") {
		t.Fatalf("slash book = %s", book)
	}
	p := ChatPage{Shell: Shell{SetUp: true, Viewer: Viewer{Name: "ada", Owner: true}}, May: allMay,
		LockLine: "For your next chat: " + prefs.words(e.providerName(prefs.Provider)),
		Locked:   prefs.Provider != ""}
	html := uiHTML(t, p)
	uiHas(t, html, "data-slash-menu",
		"For your next chat: Locked to Home box / small", "Unlock", "/ commands · @agent")
}
