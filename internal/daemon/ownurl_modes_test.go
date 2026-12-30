package daemon

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"zmora/internal/core"
)

func webGetCall(url string) core.Call {
	return core.Call{ToolRequested: core.ToolRequested{CallID: "c1", Tool: "web_get",
		Class: core.ClassExternalRead, Input: json.RawMessage(`{"url":` + quoted(url) + `}`)}}
}

func quoted(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// Dec 29 QA: fetching Zmora's own public address got a bare 403. It is now
// answered by the harness with guidance, and platform/timeline reads are
// satisfied from the record; other sites are untouched.
func TestOwnWebGetIntercepted(t *testing.T) {
	e, _ := fullEngine(t)
	if err := e.SetSite("ada", "https://zmora.example.com", false); err != nil {
		t.Fatal(err)
	}
	task := core.Task{ID: "t_self", Profile: "ada"}
	for _, url := range []string{
		"https://zmora.example.com/",
		"https://ZMORA.example.com/api/v1/platform",
		"http://127.0.0.1:8080/api/v1/platform",
		"http://localhost/api/v1/tasks/t_self/timeline",
	} {
		out, own := e.answerOwnWebGet(context.Background(), task, webGetCall(url))
		if !own || !strings.Contains(out, "platform") || !strings.Contains(out, "task_timeline") {
			t.Errorf("%s: own=%v out=%q", url, own, out)
		}
		if strings.Contains(out, "403") {
			t.Errorf("%s: still a bare 403: %q", url, out)
		}
	}
	// The platform read is satisfied, with the version in it.
	out, _ := e.answerOwnWebGet(context.Background(), task, webGetCall("https://zmora.example.com/api/v1/platform"))
	if !strings.Contains(out, `"version"`) || !strings.Contains(out, "approvals_detail") {
		t.Errorf("platform read not satisfied: %q", out)
	}
	// Another task's timeline is not this task's to read.
	out, own := e.answerOwnWebGet(context.Background(), task, webGetCall("https://zmora.example.com/api/v1/tasks/t_other/timeline"))
	if !own || !strings.Contains(out, "not this task's to read") {
		t.Errorf("foreign timeline: own=%v out=%q", own, out)
	}
	// Not ours: other sites, lookalike hosts, loopback non-API paths.
	for _, url := range []string{
		"https://example.com/api/v1/platform",
		"https://zmora.example.com.evil.example/",
		"https://user@zmora.example.com/",
		"http://127.0.0.1:9999/some/other/service",
	} {
		if _, own := e.answerOwnWebGet(context.Background(), task, webGetCall(url)); own {
			t.Errorf("%s wrongly taken as Zmora's own address", url)
		}
	}
	// No approval card for a fetch that never happens: requestApproval says
	// yes itself, with the reason in the record.
	var decided []core.Decided
	emit := func(typ string, p any) error {
		if typ == core.EvApprovalDecided {
			decided = append(decided, p.(core.Decided))
		}
		return nil
	}
	if err := e.requestApproval(context.Background(), task, webGetCall("https://zmora.example.com/"), emit); err != nil {
		t.Fatal(err)
	}
	if len(decided) != 1 || decided[0].Decision != core.Approve ||
		!strings.Contains(decided[0].Reason, "own address") {
		t.Fatalf("own-address approval: %+v", decided)
	}
}

// YOLO's end is surfaced everywhere approvals are, and noted in the record
// once — never a silent fall back to a bare "ask".
func TestYoloExpirySurfacedAndNoted(t *testing.T) {
	e, _ := fullEngine(t)
	if _, err := e.SetMode("ada", "ada", core.ModeYolo); err != nil {
		t.Fatal(err)
	}
	set, mode := e.ModeOf("ada")
	if mode != core.ModeYolo || set.Until == "" {
		t.Fatalf("yolo not on: %+v %q", set, mode)
	}
	if line := e.approvalsLine("ada"); !strings.Contains(line, "yolo is on") ||
		!strings.Contains(line, set.Until) {
		t.Errorf("approvals line while on: %q", line)
	}
	if d := e.approvalsDetail("ada"); d["yolo_until"] != set.Until {
		t.Errorf("approvals detail while on: %+v", d)
	}
	// Move the end into the past, as 12 hours passing would.
	e.mu.Lock()
	m := e.modes["ada"]
	m.Until = time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	e.modes["ada"] = m
	e.mu.Unlock()
	if line := e.approvalsLine("ada"); !strings.Contains(line, "YOLO ended at "+m.Until) {
		t.Errorf("approvals line after expiry: %q", line)
	}
	if words := e.modeWords("ada"); !strings.Contains(words, "YOLO ended at "+m.Until) {
		t.Errorf("/approve after expiry: %q", words)
	}
	if d := e.approvalsDetail("ada"); d["mode"] != "ask" || d["yolo_ended_at"] != m.Until {
		t.Errorf("approvals detail after expiry: %+v", d)
	}
	status, err := e.hostStatus(context.Background(), "ada")
	if err != nil || !strings.Contains(status, "YOLO ended at "+m.Until) {
		t.Errorf("host_status after expiry: %v %q", err, status)
	}
	// The expiry is noted in the record, once, however often the ticker runs.
	for i := 0; i < 3; i++ {
		if err := e.expireModes(time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	evs, err := e.store.OfType(core.EvSettings)
	if err != nil {
		t.Fatal(err)
	}
	notes := 0
	for _, ev := range evs {
		var c modeChange
		if json.Unmarshal(ev.Payload, &c) == nil && c.Ended == m.Until {
			notes++
			if !strings.Contains(c.What, "YOLO ended") {
				t.Errorf("expiry note: %q", c.What)
			}
		}
	}
	if notes != 1 {
		t.Fatalf("expiry noted %d times, want once", notes)
	}
	// Turning YOLO on again is not ended by the old note.
	if _, err := e.SetMode("ada", "ada", core.ModeYolo); err != nil {
		t.Fatal(err)
	}
	if err := e.expireModes(time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, mode := e.ModeOf("ada"); mode != core.ModeYolo {
		t.Fatal("fresh YOLO was ended by the old expiry")
	}
}

// An always-allow covers the person's tasks whoever started them, agent seat
// included, like approve all and YOLO already did; other people's tasks and
// non-grantable classes still ask.
func TestAlwaysAllowCoversAgentStartedTasks(t *testing.T) {
	e, _ := fullEngine(t)
	approval := core.Approval{CallID: "c1", Tool: "web_get", Class: core.ClassExternalRead,
		Input: json.RawMessage(`{"url":"https://docs.example.com/x"}`)}
	scope, ok := core.ScopeOf(approval)
	if !ok {
		t.Fatal("web_get scope not grantable")
	}
	e.mu.Lock()
	if e.grants == nil {
		e.grants = map[string]*core.Grant{}
	}
	e.grants["g_1"] = &core.Grant{ID: "g_1", Person: "ada", By: "ada", Scope: scope}
	e.mu.Unlock()

	agentTask := core.Task{ID: "t_agent", Profile: "ada",
		Spec: core.Spec{Agent: &core.ByAgent{ID: "k_muse", Full: true}}}
	if g, ok := e.grantFor(agentTask, approval); !ok || g.ID != "g_1" {
		t.Fatalf("agent-started task not covered: %+v %v", g, ok)
	}
	if why := e.mayGrant(agentTask, approval, "ada"); why != "" {
		t.Errorf("cannot always-allow from an agent task's card: %q", why)
	}
	other := core.Task{ID: "t_ben", Profile: "ben",
		Spec: core.Spec{Agent: &core.ByAgent{ID: "k_muse", Full: true}}}
	if _, ok := e.grantFor(other, approval); ok {
		t.Error("ada's always-allow covered ben's task")
	}
	spend := core.Approval{CallID: "c2", Tool: "web_get", Class: core.ClassSpend,
		Input: json.RawMessage(`{"url":"https://docs.example.com/x"}`)}
	if _, ok := e.grantFor(agentTask, spend); ok {
		t.Error("always-allow covered a spending call")
	}
}
