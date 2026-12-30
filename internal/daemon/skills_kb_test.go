package daemon

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"zmora/internal/core"
	"zmora/internal/learn"
	"zmora/internal/skill"
)

func ownerTask(id string) core.Task {
	// Served by a paid model, as a trusted owner's chat normally is:
	// skill_write from it adopts at once. Free/local authorship is
	// covered in provenance_judge_test.go.
	return core.Task{ID: id, Profile: "ada", Tier: core.TierOrchestrator,
		Spec: core.Spec{Goal: "g", Brief: "b", Trusted: true, Capabilities: []string{"read", "work"}},
		Steps: []core.Step{{N: 1, Provider: "claude-code", Billing: core.BillingSubscription,
			Response: &core.ModelResponded{Step: 1, Model: "claude-sonnet"}}}}}

func seatTask(id string, full, memory bool) core.Task {
	return core.Task{ID: id, Profile: "ada", Tier: core.TierOrchestrator,
		Spec: core.Spec{Goal: "g", Brief: "b", Trusted: full,
			Agent:        &core.ByAgent{ID: "seat1", Memory: memory, Full: full},
			Capabilities: []string{"read", "work"}}}
}

// The whole skill loop in one place: written unprompted, read back as
// reuse (counted), updated to a new version with the old kept, attached
// by goal match, and revoked by the agent — with plain seats refused.
func TestSkillLoopReuseVersionAutoAttachRevoke(t *testing.T) {
	e, _ := fullEngine(t)
	write := skillWrite{Name: "kb-status-report", Description: "Report knowledge base status, stale notes and version drift.",
		Body: "List the notes, flag stale ones, report counts.", Why: "worked it out by hand twice", Needs: "read,work"}
	out, err := e.skillWriteTool(ownerTask("t_write"), write)
	if err != nil || !strings.Contains(out, "kb-status-report@1.0.0 is kept and in use") {
		t.Fatalf("%q %v", out, err)
	}

	// Reuse by reading: counted once, however often it is read.
	for range 2 {
		if out, err = e.skillList(ownerTask("t_read"), "kb-status-report"); err != nil ||
			!strings.Contains(out, "List the notes") {
			t.Fatalf("%q %v", out, err)
		}
	}
	evs, err := e.store.Events("", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	reused := 0
	for _, ev := range evs {
		if ev.Type == skill.EvReused {
			reused++
		}
	}
	if reused != 1 {
		t.Fatalf("%d reuse events, want 1", reused)
	}
	e.mu.Lock()
	cur, _ := e.learned.Skills().Current("ada", "kb-status-report")
	used := e.learned.Skills().Used("t_read", cur.Hash)
	e.mu.Unlock()
	if !used {
		t.Fatal("reuse not in the tally fold")
	}

	// Update from reuse: same name, new version, prior retained.
	write.Body = "List the notes with kb_list, flag stale ones, report counts and drift."
	write.Why = "reuse showed kb_list flags stale notes itself"
	out, err = e.skillWriteTool(ownerTask("t_read"), write)
	if err != nil || !strings.Contains(out, "kb-status-report@1.1.0 is kept and in use") {
		t.Fatalf("%q %v", out, err)
	}
	out, err = e.skillList(ownerTask("t_read"), "kb-status-report")
	if err != nil || !strings.Contains(out, "earlier versions kept: kb-status-report@1.0.0") {
		t.Fatalf("%q %v", out, err)
	}

	// Auto-attach by goal; an unrelated goal gets nothing; a brief that
	// names its skills gets no additions.
	sp := core.Normalize(core.Spec{Goal: "knowledge base status report", Brief: "how stale are the notes, any version drift?",
		Tier: core.TierOrchestrator, Scope: []string{"."}, Output: core.ReadOnly, Capabilities: []string{"read", "work"}})
	if bad := e.equip("ada", &sp); len(bad) > 0 || len(sp.SkillPins) != 1 || sp.SkillPins[0].Version != "1.1.0" ||
		len(sp.AutoSkills) != 1 || !strings.Contains(sp.AutoSkills[0], "matched") {
		t.Fatalf("auto-attach: bad=%v pins=%+v auto=%v", bad, sp.SkillPins, sp.AutoSkills)
	}
	sp = core.Normalize(core.Spec{Goal: "water the plants", Brief: "the fern by the window",
		Tier: core.TierOrchestrator, Scope: []string{"."}, Output: core.ReadOnly, Capabilities: []string{"read", "work"}})
	if bad := e.equip("ada", &sp); len(bad) > 0 || len(sp.SkillPins) != 0 {
		t.Fatalf("unrelated attached: bad=%v pins=%+v", bad, sp.SkillPins)
	}

	// Revoke: plain seat refused, trusted owner retires it, audited.
	if _, err := e.skillRevokeTool(seatTask("t_plain", false, true), "kb-status-report", "wrong"); err == nil {
		t.Fatal("plain seat revoked a skill")
	}
	if core.ToolProblem(seatTask("t_plain", false, true), "skill_revoke") == "" {
		t.Fatal("plain seat is offered skill_revoke")
	}
	out, err = e.skillRevokeTool(ownerTask("t_read"), "kb-status-report", "superseded by the platform flag")
	if err != nil || !strings.Contains(out, "retired") {
		t.Fatalf("%q %v", out, err)
	}
	if out, err = e.skillList(ownerTask("t_read"), ""); err != nil || strings.Contains(out, "kb-status-report (") {
		t.Fatalf("catalogue after revoke: %q %v", out, err)
	}
	// And auto-attach no longer finds it.
	sp = core.Normalize(core.Spec{Goal: "knowledge base status report", Brief: "stale notes version drift",
		Tier: core.TierOrchestrator, Scope: []string{"."}, Output: core.ReadOnly, Capabilities: []string{"read", "work"}})
	if bad := e.equip("ada", &sp); len(bad) > 0 || len(sp.SkillPins) != 0 {
		t.Fatalf("revoked skill auto-attached: %v %+v", bad, sp.SkillPins)
	}
}

// Trouble findings accumulate into a drafting task whose skill_write is a
// proposal for the owner, never adopted by standing scope.
func TestDraftingFromTroubleFindings(t *testing.T) {
	e, _ := fullEngine(t)
	// Two tasks with a counted signal each, then two skill-level findings.
	for _, id := range []string{"t_a", "t_b"} {
		if err := e.commit(core.EvTaskCreated, "ada", id, core.Normalize(core.Spec{
			Goal: "g", Brief: "b", Tier: core.TierOrchestrator, Scope: []string{"."}, Output: core.ReadOnly})); err != nil {
			t.Fatal(err)
		}
		if err := e.commit(core.EvTaskDispatched, "ada", id, core.Dispatched{Tier: core.TierOrchestrator}); err != nil {
			t.Fatal(err)
		}
		if err := e.commit(core.EvTaskFailed, "ada", id, core.Failed{Reason: "no evidence"}); err != nil {
			t.Fatal(err)
		}
	}
	for _, problem := range []string{"ends without evidence", "guesses the version"} {
		err := e.record(func() ([]core.Event, error) {
			return one(e.learned.Find("ada", learn.Finding{
				Task: "t_a", Causes: []learn.Cause{{Class: learn.TaskFailed, Reason: "no evidence"}},
				Tasks: []string{"t_a", "t_b"}, Count: 2, Problem: problem,
				Fix: "a skill that says to show evidence", Level: "skill"}))
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := e.maybeDraftFromFindings("ada"); err != nil {
		t.Fatal(err)
	}
	var draft *core.Task
	for _, task := range e.Tasks() {
		if task.Spec.DraftOnly {
			task := task
			draft = &task
		}
	}
	if draft == nil || !strings.Contains(draft.Spec.Brief, "ends without evidence") || draft.Spec.IsTrusted() {
		t.Fatalf("drafting task: %+v", draft)
	}
	// Again: covered findings are not drafted twice.
	if err := e.maybeDraftFromFindings("ada"); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, task := range e.Tasks() {
		if task.Spec.DraftOnly {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d drafting tasks", n)
	}
	// Its skill_write proposes; nothing goes into use unreviewed.
	out, err := e.skillWriteTool(*draft, skillWrite{Name: "show-evidence",
		Description: "End work with the evidence that shows it worked.",
		Body:        "Run the check, paste its output as evidence.", Why: "the findings above", Needs: "read,work"})
	if err != nil || !strings.Contains(out, "proposal") {
		t.Fatalf("%q %v", out, err)
	}
	e.mu.Lock()
	_, inUse := e.learned.Skills().Current("ada", "show-evidence")
	e.mu.Unlock()
	if inUse {
		t.Fatal("drafted skill adopted without review")
	}
}

// Knowledge base: seats read, trusted writes, stale notes flagged in
// listing/platform/heartbeat, update carries a diff, archive moves and
// never deletes, private folders and path escapes stay out.
func TestKnowledgeBaseToolsAndStale(t *testing.T) {
	e, d := fullEngine(t) // ada's kb at d/kb, log.md changelog, diary private, build v0.2.8
	kb := filepath.Join(d, "kb")
	stale := "# Zmora\nThis install runs Zmora v0.2.1 and the notes say so.\n"
	if err := os.WriteFile(filepath.Join(kb, "zmora.md"), []byte(stale), 0o644); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(kb, "old.md")
	if err := os.WriteFile(old, []byte("# Old\nnothing recent\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	when := time.Now().Add(-100 * 24 * time.Hour)
	if err := os.Chtimes(old, when, when); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(kb, "diary"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(kb, "diary", "secret.md"), []byte("secret\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	out, err := e.kbTool(seatTask("t_plain", false, true), "kb_list", kbIn{})
	if err != nil || !strings.Contains(out, "zmora.md [stale: claims Zmora v0.2.1, this is v0.2.8]") ||
		!strings.Contains(out, "old.md [stale: untouched 100 days]") || strings.Contains(out, "secret") {
		t.Fatalf("kb_list: %q %v", out, err)
	}
	if got := e.platformState(context.Background(), "ada", nil)["knowledge_base_stale"]; got == nil {
		t.Fatal("platform does not flag stale notes")
	}
	h, err := e.heartbeat(core.Schedule{Profile: "ada", Kind: core.RunsHeartbeat})
	if err != nil || !strings.Contains(strings.Join(h.Warnings, "\n"), "zmora.md is stale") {
		t.Fatalf("heartbeat: %v %v", h.Warnings, err)
	}

	// Plain seat reads; writing, private folders and escapes are refused.
	out, err = e.kbTool(seatTask("t_plain", false, true), "kb_read", kbIn{Path: "zmora.md"})
	if err != nil || !strings.Contains(out, "hash: ") {
		t.Fatalf("plain kb_read: %q %v", out, err)
	}
	hash := strings.Fields(strings.Split(out, "\n")[0])[1]
	if _, err := e.kbTool(seatTask("t_plain", false, true), "kb_update",
		kbIn{Path: "zmora.md", Text: "x\n", Hash: hash, What: "fix"}); err == nil {
		t.Fatal("plain seat updated the knowledge base")
	}
	if _, err := e.kbTool(seatTask("t_priv", false, false), "kb_read", kbIn{Path: "zmora.md"}); err == nil {
		t.Fatal("private seat read the knowledge base")
	}
	if _, err := e.kbTool(ownerTask("t_o"), "kb_read", kbIn{Path: "diary/secret.md"}); err == nil {
		t.Fatal("private folder read through kb")
	}
	if _, err := e.kbTool(ownerTask("t_o"), "kb_read", kbIn{Path: "../zmora.md"}); err == nil {
		t.Fatal("path escape read through kb")
	}

	// Trusted update with evidence: diff shown, changelog line, flag clears.
	fixed := "# Zmora\nThis install runs Zmora v0.2.8, checked against platform.\n"
	out, err = e.kbTool(ownerTask("t_o"), "kb_update",
		kbIn{Path: "zmora.md", Text: fixed, Hash: hash, What: "version corrected; platform says v0.2.8"})
	if err != nil || !strings.Contains(out, "-This install runs Zmora v0.2.1") ||
		!strings.Contains(out, "+This install runs Zmora v0.2.8") {
		t.Fatalf("kb_update: %q %v", out, err)
	}
	if log, _ := os.ReadFile(filepath.Join(kb, "log.md")); !strings.Contains(string(log), "zmora.md") {
		t.Fatalf("changelog: %s", log)
	}
	for _, s := range e.kbStaleNotes("ada", time.Now()) {
		if s.Path == "zmora.md" {
			t.Fatalf("still stale after fix: %+v", s)
		}
	}

	// Write creates, refuses to overwrite unseen; archive moves, keeps text.
	if _, err := e.kbTool(ownerTask("t_o"), "kb_write",
		kbIn{Path: "new.md", Text: "# New\n", What: "first note"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.kbTool(ownerTask("t_o"), "kb_write",
		kbIn{Path: "new.md", Text: "# Other\n", What: "overwrite"}); err == nil {
		t.Fatal("kb_write overwrote an existing note")
	}
	out, err = e.kbTool(ownerTask("t_o"), "kb_archive", kbIn{Path: "old.md", Why: "untouched 100 days, superseded"})
	if err != nil || !strings.Contains(out, "Archive/old.md") {
		t.Fatalf("kb_archive: %q %v", out, err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatal("archived note still at the old path")
	}
	if b, err := os.ReadFile(filepath.Join(kb, "Archive", "old.md")); err != nil || !strings.Contains(string(b), "nothing recent") {
		t.Fatalf("archived note lost: %q %v", b, err)
	}
}
