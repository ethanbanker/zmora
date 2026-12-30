package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"zmora/internal/core"
	"zmora/internal/model"
)

// Crack 2: kb_update with no changelog set refused every write and the
// agent could not set the field. A trusted write now fills in the
// default, persists it, creates the changelog note, and the change is
// visible in platform/observability audit.
func TestKBWriteWithNoChangelogSet(t *testing.T) {
	e, d := fullEngine(t)
	kb := filepath.Join(d, "kb")
	if err := e.cfg.Settings.Update(func(c *model.Config) error {
		c.People[0].Notes.Changelog = ""
		return nil
	}, nil); err != nil {
		t.Fatal(err)
	}
	stale := "# Zmora\nThis install runs Zmora v0.2.1.\n"
	if err := os.WriteFile(filepath.Join(kb, "zmora.md"), []byte(stale), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := e.kbTool(ownerTask("t_o"), "kb_read", kbIn{Path: "zmora.md"})
	if err != nil {
		t.Fatal(err)
	}
	hash := strings.Fields(strings.Split(out, "\n")[0])[1]
	out, err = e.kbTool(ownerTask("t_o"), "kb_update", kbIn{Path: "zmora.md",
		Text: "# Zmora\nThis install runs Zmora v0.2.8.\n", Hash: hash, What: "version corrected"})
	if err != nil {
		t.Fatalf("kb_update with unset changelog: %v", err)
	}
	if !strings.Contains(out, "+This install runs Zmora v0.2.8") {
		t.Error(out)
	}
	if log, _ := os.ReadFile(filepath.Join(kb, "Changelog.md")); !strings.Contains(string(log), "zmora.md") {
		t.Fatalf("default changelog not created/written: %s", log)
	}
	p, _ := e.cfg.Settings.Config().Person("ada")
	if p.Notes.Changelog != "Changelog.md" {
		t.Fatalf("changelog not persisted: %q", p.Notes.Changelog)
	}
	plat := e.platformState(context.Background(), "ada", nil)
	changes, _ := plat["knowledge_base_changes"].([]kbChangeView)
	if len(changes) == 0 || changes[0].Path != "zmora.md" || !strings.Contains(changes[0].Diff, "v0.2.8") {
		t.Fatalf("platform kb audit: %+v", plat["knowledge_base_changes"])
	}
	if got := e.observabilityOf().KnowledgeBaseChanges; len(got) == 0 || got[0].Path != "zmora.md" {
		t.Fatalf("observability kb audit: %+v", got)
	}
	// A changelog already set is never overwritten by the default.
	if set, err := e.cfg.Settings.SetNotesChangelog("ada", "other.md"); err != nil || set {
		t.Fatalf("SetNotesChangelog overwrote: %v %v", set, err)
	}
}

// Crack 1 (tools): plugin_disable/delete are trusted-only, recorded, and
// the plugin's tools stop being offered.
func TestPluginDisableDeleteTools(t *testing.T) {
	e, _ := autonomyEngine(t)
	task := registeredOwnerTask(e, "t_plugin", "ada", true)
	call := core.Call{CallID: "c_plugin", Tool: "plugin_write", Class: core.ClassWork}
	if _, err := e.pluginWriteTool(context.Background(), task, call, wordWrite()); err != nil {
		t.Fatal(err)
	}
	plain := seatTask("t_plain", false, true)
	if _, err := e.pluginDisableTool(plain, "word-tools", "", "x"); err == nil {
		t.Fatal("plain seat disabled a plugin")
	}
	out, err := e.pluginDisableTool(task, "word-tools", "", "not needed now")
	if err != nil || !strings.Contains(out, "is off") {
		t.Fatalf("disable: %q %v", out, err)
	}
	if tools := e.pluginTools(task, nil); len(tools) != 0 {
		t.Error("disabled plugin still offered", tools)
	}
	out, err = e.pluginDisableTool(task, "word-tools", "", "again")
	if err != nil || !strings.Contains(out, "already off") {
		t.Fatalf("disable again: %q %v", out, err)
	}
	if _, err := e.pluginDeleteTool(plain, "word-tools", "x"); err == nil {
		t.Fatal("plain seat deleted a plugin")
	}
	out, err = e.pluginDeleteTool(task, "word-tools", "done with it")
	if err != nil || !strings.Contains(out, "deleted") {
		t.Fatalf("delete: %q %v", out, err)
	}
	if _, ok := e.cfg.Settings.PluginOf("ada", "word-tools"); ok {
		t.Fatal("plugin still kept after delete")
	}
	// The audit trail: settings changes in the log name both actions.
	evs, err := e.store.OfType(core.EvSettings)
	if err != nil {
		t.Fatal(err)
	}
	var all strings.Builder
	for _, ev := range evs {
		all.Write(ev.Payload)
	}
	for _, want := range []string{"switched plugin word-tools", "deleted plugin word-tools"} {
		if !strings.Contains(all.String(), want) {
			t.Errorf("audit lacks %q", want)
		}
	}
}

// Crack 5: install output carries probe evidence; connector_list/remove
// are trusted-only and recorded.
func TestConnectorProbeEvidenceListRemove(t *testing.T) {
	e, _ := autonomyEngine(t)
	e.probeOpen = func(ctx context.Context, person string, c model.Connection, test string) (int, error) {
		return 200, nil
	}
	task := registeredOwnerTask(e, "t_open", "ada", true)
	out, err := e.connectTool(context.Background(), task, connectCall("c_open",
		`{"api":"https://api.open-meteo.com","name":"qa-weather-2339","test":"/v1/forecast?latitude=1&longitude=2","why":"weather"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Probe: GET https://api.open-meteo.com/v1/forecast?latitude=1&longitude=2 answered 200") {
		t.Fatalf("install output lacks probe evidence: %q", out)
	}
	plain := seatTask("t_plain", false, true)
	if _, err := e.connectorListTool(plain); err == nil {
		t.Fatal("plain seat listed connectors")
	}
	list, err := e.connectorListTool(task)
	if err != nil || !strings.Contains(list, "qa-weather-2339") || !strings.Contains(list, "without a key") {
		t.Fatalf("connector_list: %q %v", list, err)
	}
	if _, err := e.connectorRemoveTool(context.Background(), plain, "", "qa-weather-2339", "x"); err == nil {
		t.Fatal("plain seat removed a connector")
	}
	out, err = e.connectorRemoveTool(context.Background(), task, "", "qa-weather-2339", "qa cleanup")
	if err != nil || !strings.Contains(out, "removed") {
		t.Fatalf("connector_remove: %q %v", out, err)
	}
	if conns := e.cfg.Settings.Connections("ada"); len(conns) != 0 {
		t.Fatalf("connections after remove: %+v", conns)
	}
	evs, _ := e.store.OfType(core.EvSettings)
	var all strings.Builder
	for _, ev := range evs {
		all.Write(ev.Payload)
	}
	if !strings.Contains(all.String(), "removed the connected account qa-weather-2339") ||
		!strings.Contains(all.String(), "answered 200") {
		t.Errorf("audit lacks removal/probe: %s", all.String())
	}
}

// Crack 6: kb-status-report must not attach on "report" (or "status
// report") alone; a genuine kb goal still attaches.
func TestSkillAutoAttachGenericWordsDoNotCarry(t *testing.T) {
	e, _ := fullEngine(t)
	write := skillWrite{Name: "kb-status-report", Description: "Report knowledge base status, stale notes and version drift.",
		Body: "List the notes, flag stale ones, report counts.", Why: "worked it out", Needs: "read,work"}
	if _, err := e.skillWriteTool(ownerTask("t_write"), write); err != nil {
		t.Fatal(err)
	}
	for _, goal := range []string{"write a report about the weather", "status report please", "check the report"} {
		sp := core.Normalize(core.Spec{Goal: goal, Brief: goal,
			Tier: core.TierOrchestrator, Scope: []string{"."}, Output: core.ReadOnly, Capabilities: []string{"read", "work"}})
		if bad := e.equip("ada", &sp); len(bad) > 0 || len(sp.SkillPins) != 0 || len(sp.AutoSkills) != 0 {
			t.Errorf("goal %q attached: bad=%v pins=%v auto=%v", goal, bad, sp.SkillPins, sp.AutoSkills)
		}
	}
	for _, goal := range []string{"kb status report", "knowledge base status report", "stale notes and version drift in the kb"} {
		sp := core.Normalize(core.Spec{Goal: goal, Brief: goal,
			Tier: core.TierOrchestrator, Scope: []string{"."}, Output: core.ReadOnly, Capabilities: []string{"read", "work"}})
		if bad := e.equip("ada", &sp); len(bad) > 0 || len(sp.AutoSkills) != 1 {
			t.Errorf("goal %q did not attach: bad=%v auto=%v", goal, bad, sp.AutoSkills)
		}
	}
}

// Crack 3 + delegate briefs: a tiny-cap worker task running on the local
// tier keeps delegate; briefs missing scope/output/verification get
// defaults instead of a refusal round.
func TestDelegateKeptUnderBudgetFallThroughAndBriefDefaults(t *testing.T) {
	// Worker task, explicit tiny cap, now running local: delegate allowed.
	tiny := core.Task{ID: "t1", Profile: "ada", Tier: core.TierHelpers,
		Spec: core.Spec{Goal: "g", Brief: "b", Tier: core.TierOrchestrator, Trusted: true,
			Capabilities: []string{"read", "work"},
			Budget:       core.Budget{MaxCostUSD: 0.001, ExplicitCost: true}}}
	if why := core.ToolProblem(tiny, "delegate"); why != "" {
		t.Fatalf("tiny-cap worker on local lost delegate: %s", why)
	}
	// A genuine local helper still cannot delegate.
	local := tiny
	local.Spec.Tier = core.TierHelpers
	local.Spec.ParentID = "p1"
	local.Spec.Trusted = false
	local.Spec.Capabilities = []string{"read"}
	local.Spec.Scope = []string{"a.txt"}
	local.Spec.Output = core.ReadOnly
	local.Spec.Verification = "$ wc -l a.txt"
	local.Spec.Budget = core.Budget{}
	if why := core.ToolProblem(local, "delegate"); why == "" {
		t.Fatal("local helper may delegate")
	}
	// Defaults: scope from parent, read-only output, words verification.
	parent := core.Task{ID: "p", Profile: "ada", Spec: core.Spec{Scope: []string{"notes/"}}}
	sp := briefDefaults(parent, core.Spec{Goal: "count", Brief: "count lines", Tier: core.TierHelpers,
		Capabilities: []string{"read"}})
	if len(sp.Scope) != 1 || sp.Scope[0] != "notes/" || sp.Output != core.ReadOnly || sp.Verification == "" {
		t.Fatalf("defaults: %+v", sp)
	}
	if bad := core.Validate(core.Normalize(sp), false); len(bad) > 0 {
		t.Fatalf("defaulted brief still refused: %v", bad)
	}
	// One file in scope: that file is the output, verified by existence.
	sp = briefDefaults(parent, core.Spec{Goal: "fix", Brief: "fix a.txt", Tier: core.TierHelpers,
		Scope: []string{"a.txt"}, Capabilities: []string{"read", "work"}})
	if sp.Output != "a.txt" || sp.Verification != "$ test -s a.txt" {
		t.Fatalf("file defaults: %+v", sp)
	}
}

// Crack 8: always-allows show in platform and observability, with uses.
func TestAlwaysAllowsVisible(t *testing.T) {
	e, _ := fullEngine(t)
	if err := e.commit(core.EvGrantMade, "ada", "", core.Grant{ID: "g1", Person: "ada", By: "ada",
		Scope: core.Scope{Tool: "web_get", Class: core.ClassExternalRead, Site: "example.com"},
		Made:  "2026-12-30T00:00:00Z", Uses: 3}); err != nil {
		t.Fatal(err)
	}
	plat := e.platformState(context.Background(), "ada", nil)
	grants, _ := plat["always_allows"].([]grantView)
	if len(grants) != 1 || grants[0].ID != "g1" || grants[0].Uses != 3 ||
		!strings.Contains(grants[0].Words, "example.com") {
		t.Fatalf("platform always_allows: %+v", plat["always_allows"])
	}
	if got := e.observabilityOf().AlwaysAllows; len(got) != 1 || got[0].Tool != "web_get" {
		t.Fatalf("observability always_allows: %+v", got)
	}
	// Another person's platform does not carry ada's grants.
	if got := e.platformState(context.Background(), "ben", nil)["always_allows"]; got != nil {
		t.Fatalf("ben sees ada's grants: %v", got)
	}
}

// Slot counters: a queued helper that has not started (tier unset, not
// yet marked held) counts as waiting, attributed to its routed chain.
func TestSlotWaitCountsQueuedNotStarted(t *testing.T) {
	e, _ := fullEngine(t)
	err := e.cfg.Settings.Update(func(c *model.Config) error {
		c.Providers = append(c.Providers, model.Provider{ID: "steam", Name: "Steam-Engine",
			Kind: "local", Owner: "ada", URL: "http://127.0.0.1:8080", Slots: 8})
		c.Chains["ada"][core.TierHelpers] = model.Chain{OnFallback: model.Tell,
			Steps: []model.Step{{Provider: "steam", Model: "qwen4-caldera"}}}
		return nil
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4; i++ {
		id := "waiting" + string(rune('1'+i))
		sp := core.Spec{Goal: "probe", Brief: "b", Tier: core.TierHelpers, ParentID: "p1",
			Scope: []string{"."}, Output: core.ReadOnly, Capabilities: []string{"read"}}
		if err := e.commit(core.EvTaskCreated, "ada", id, sp); err != nil {
			t.Fatal(err)
		}
	}
	out := e.platformState(context.Background(), "ada", nil)
	if out["waiting_for_slot"] != 4 {
		t.Fatalf("waiting_for_slot %v, want 4", out["waiting_for_slot"])
	}
	b, _ := json.Marshal(out["slots"])
	var slots []providerSlots
	if err := json.Unmarshal(b, &slots); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, ps := range slots {
		if ps.Provider == "steam" {
			found = true
			if ps.Queued != 4 || len(ps.Waiting) != 4 {
				t.Fatalf("steam queued %d waiting %d", ps.Queued, len(ps.Waiting))
			}
		}
	}
	if !found {
		t.Fatalf("no steam slot row: %+v", slots)
	}
}

// Daemon flap: a driving failure backs the task off and shows on
// platform; it does not cancel the run.
func TestDriveErrorBacksOffNotKills(t *testing.T) {
	e, _ := fullEngine(t)
	task := core.Task{ID: "t1", Profile: "ada", State: core.StateQueued}
	if !e.ready(task) {
		t.Fatal("fresh task not ready")
	}
	e.noteDriveErr("t1", errors.New("commit failed"))
	if e.ready(task) {
		t.Fatal("backed-off task still ready")
	}
	plat := e.platformState(context.Background(), "ada", nil)
	errs, _ := plat["drive_errors"].([]driveErr)
	if len(errs) != 1 || errs[0].Task != "t1" || !strings.Contains(errs[0].Why, "commit failed") {
		t.Fatalf("platform drive_errors: %+v", plat["drive_errors"])
	}
	e.clearDriveErr("t1")
	if !e.ready(task) {
		t.Fatal("cleared task not ready")
	}
}

// Crack 4 (same task): a task that just remembered a fact gets it back
// from recall in the same task, even when the query is mostly stopwords.
func TestSameTaskRecallSurfacesOwnSave(t *testing.T) {
	e, _ := fullEngine(t)
	if err := e.commit(core.EvTaskCreated, "ada", "t_chat",
		core.Spec{Goal: "chat", Brief: "chat", Trusted: true, Capabilities: []string{"read", "work"}}); err != nil {
		t.Fatal(err)
	}
	chat, _ := e.Task("t_chat")
	call := func(tool, input string) (string, error) {
		return e.insideTool(context.Background(), chat, core.Call{Tool: tool, Input: json.RawMessage(input)})
	}
	if _, err := call("remember", `{"claim":"The qa code is qa-weather-2339.","subject":"qa code","value":"qa-weather-2339"}`); err != nil {
		t.Fatal(err)
	}
	out, err := call("recall", `{"query":"what was that qa code again"}`)
	if err != nil || !strings.Contains(out, "qa-weather-2339") {
		t.Fatalf("same-task recall: %q %v", out, err)
	}
}
