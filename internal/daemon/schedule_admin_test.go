package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"zmora/internal/core"
	"zmora/internal/memory"
)

// The Dec 29 QA gap: schedule create/run/remove were web-session only and a
// full-access seat got 403/404. Now the admin API and MCP do them, audited,
// and plain seats, a non-owner's full seat and a revoked full seat do not.
func TestFullSeatManagesSchedules(t *testing.T) {
	e, _ := fullEngine(t)
	full := seatKey("f10001", "ada", "muse", Rights{Full: true, TaskUSD: 1, DayUSD: 5})
	plain := seatKey("p10001", "ada", "other", Rights{Files: true, TaskUSD: 1, DayUSD: 5})
	bens := seatKey("f20001", "ben", "bens", Rights{Full: true, TaskUSD: 1, DayUSD: 5})
	s := &web{e: e}
	mux := http.NewServeMux()
	s.adminRoutes(mux)
	s.observeRoutes(mux)
	do := func(k APIKey, method, path, body string) (int, string) {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r = r.WithContext(context.WithValue(r.Context(), keyKey{}, k))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	create := `{"name":"nightly check","cron":"0 3 * * *","kind":"task","goal":"Check the harbour","brief":"Look at the harbour light and report."}`
	for _, k := range []APIKey{plain, bens} {
		if code, body := do(k, "POST", "/api/v1/admin/schedules", create); code != 403 {
			t.Fatalf("%s created a schedule: %d %s", k.Name, code, body)
		}
		if code, _ := do(k, "GET", "/api/v1/admin/schedules", ""); code != 403 {
			t.Fatalf("%s listed schedules: %d", k.Name, code)
		}
	}
	code, body := do(full, "POST", "/api/v1/admin/schedules", create)
	if code != 200 {
		t.Fatalf("full seat create: %d %s", code, body)
	}
	var made struct {
		ID string `json:"id"`
	}
	json.Unmarshal([]byte(body), &made)
	if made.ID == "" {
		t.Fatalf("no id: %s", body)
	}
	// Update changes only the fields given.
	if code, body := do(full, "POST", "/api/v1/admin/schedules/"+made.ID, `{"enabled":false}`); code != 200 ||
		!strings.Contains(body, `"enabled":false`) || !strings.Contains(body, "nightly check") {
		t.Fatalf("update: %d %s", code, body)
	}
	if code, body := do(plain, "POST", "/api/v1/admin/schedules/"+made.ID+"/run", ""); code != 403 {
		t.Fatalf("plain seat ran it: %d %s", code, body)
	}
	// A reminder runs at once and says so; a one-off task schedule is kept.
	code, body = do(full, "POST", "/api/v1/admin/schedules",
		`{"name":"call Ann","cron":"0 9 * * *","kind":"reminder","text":"call Ann"}`)
	if code != 200 {
		t.Fatalf("reminder create: %d %s", code, body)
	}
	json.Unmarshal([]byte(body), &made)
	if code, body := do(full, "POST", "/api/v1/admin/schedules/"+made.ID+"/run", ""); code != 200 ||
		!strings.Contains(body, `"ran":true`) {
		t.Fatalf("run: %d %s", code, body)
	}
	if code, body := do(full, "GET", "/api/v1/admin/schedules", ""); code != 200 ||
		!strings.Contains(body, "call Ann") || !strings.Contains(body, "last_run") {
		t.Fatalf("list: %d %s", code, body)
	}
	if code, body := do(full, "POST", "/api/v1/admin/schedules/"+made.ID+"/remove", ""); code != 200 {
		t.Fatalf("remove: %d %s", code, body)
	}
	if code, _ := do(full, "POST", "/api/v1/admin/schedules/"+made.ID+"/remove", ""); code != 404 {
		t.Fatalf("remove again: %d", code)
	}
	// Revoking Full revokes it on the next request.
	revoked := full
	g := Rights{Files: true, TaskUSD: 1, DayUSD: 5}
	revoked.Agent = &g
	if code, _ := do(revoked, "GET", "/api/v1/admin/schedules", ""); code != 403 {
		t.Fatalf("revoked full seat listed schedules: %d", code)
	}
	// The changes are in the record with the seat's name.
	evs, err := e.store.Events("", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	var log strings.Builder
	for _, ev := range evs {
		log.Write(ev.Payload)
		log.WriteByte('\n')
	}
	for _, want := range []string{"the agent muse made schedule", "the agent muse changed schedule",
		"the agent muse ran schedule", "the agent muse removed schedule"} {
		if !strings.Contains(log.String(), want) {
			t.Fatalf("audit missing %q", want)
		}
	}
	// MCP does the same, and refuses a plain seat.
	r := httptest.NewRequest("POST", "/api/mcp", nil)
	r = r.WithContext(context.WithValue(r.Context(), keyKey{}, plain))
	if _, _, err := s.mcpCall(r, "schedules", json.RawMessage(`{"action":"list"}`)); err == nil {
		t.Fatal("plain seat listed schedules over MCP")
	}
	r = r.WithContext(context.WithValue(r.Context(), keyKey{}, full))
	text, _, err := s.mcpCall(r, "schedules", json.RawMessage(
		`{"action":"create","name":"mcp reminder","cron":"0 8 * * *","kind":"reminder","text":"stretch"}`))
	if err != nil || !strings.Contains(text, "mcp reminder") {
		t.Fatalf("mcp create: %s %v", text, err)
	}
	var out struct {
		ID string `json:"id"`
	}
	json.Unmarshal([]byte(text), &out)
	if _, _, err := s.mcpCall(r, "schedules", json.RawMessage(`{"action":"remove","id":"`+out.ID+`"}`)); err != nil {
		t.Fatalf("mcp remove: %v", err)
	}
}

func seedFact(t *testing.T, e *Engine, profile, task, claim, subject, value string) string {
	t.Helper()
	if _, ok := e.Task(task); !ok {
		if err := e.commit(core.EvTaskCreated, profile, task,
			core.Spec{Goal: "seed", Brief: "seed", Trusted: true}); err != nil {
			t.Fatal(err)
		}
	}
	err := e.record(func() ([]core.Event, error) {
		var ev core.Event
		err := e.memory.Read(func(s *memory.State) (err error) {
			ev, err = s.Learn(memory.Grant{Profile: profile}, memory.Fact{
				Claim: claim, Subject: subject, Value: value, Task: task, Confidence: 0.8}, false)
			return err
		})
		return one(ev, err)
	})
	if err != nil {
		t.Fatal(err)
	}
	var id string
	e.memory.Read(func(s *memory.State) error {
		for _, r := range s.List(memory.Grant{Profile: profile, ReadShared: true}) {
			if r.Kind == memory.KindFact && r.Value == value {
				id = r.ID
			}
		}
		return nil
	})
	if id == "" {
		t.Fatalf("seeded fact %q not found", value)
	}
	return id
}

// A full-access seat retracts a wrong record over the admin API and MCP,
// audited; a plain seat cannot.
func TestFullSeatRetractsMemory(t *testing.T) {
	e, _ := fullEngine(t)
	full := seatKey("f10001", "ada", "muse", Rights{Full: true, TaskUSD: 1, DayUSD: 5})
	plain := seatKey("p10001", "ada", "other", Rights{Memory: true, TaskUSD: 1, DayUSD: 5})
	s := &web{e: e}
	mux := http.NewServeMux()
	s.observeRoutes(mux)
	do := func(k APIKey, method, path, body string) (int, string) {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r = r.WithContext(context.WithValue(r.Context(), keyKey{}, k))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	id := seedFact(t, e, "ada", "t_seed", "Staging port is 8080.", "staging port", "8080")
	if code, body := do(plain, "POST", "/api/v1/admin/memory/"+id+"/retract", `{"reason":"wrong"}`); code != 403 {
		t.Fatalf("plain seat retracted: %d %s", code, body)
	}
	if code, body := do(full, "GET", "/api/v1/admin/memory?q=staging+port&limit=5", ""); code != 200 ||
		!strings.Contains(body, id) || !strings.Contains(body, `"subject":"staging port"`) {
		t.Fatalf("memory search: %d %s", code, body)
	}
	if code, body := do(full, "POST", "/api/v1/admin/memory/"+id+"/retract", `{"reason":"the port moved"}`); code != 200 {
		t.Fatalf("full seat retract: %d %s", code, body)
	}
	if code, body := do(full, "GET", "/api/v1/admin/memory?q=staging+port", ""); code != 200 ||
		strings.Contains(body, id) {
		t.Fatalf("retracted fact still listed: %d %s", code, body)
	}
	evs, _ := e.store.Events("", 0, 0)
	var log strings.Builder
	for _, ev := range evs {
		log.Write(ev.Payload)
	}
	if !strings.Contains(log.String(), "agent:muse") || !strings.Contains(log.String(), "the port moved") {
		t.Fatal("retract not audited")
	}
	// MCP too.
	id = seedFact(t, e, "ada", "t_seed", "Staging host is old.", "staging host", "old")
	r := httptest.NewRequest("POST", "/api/mcp", nil)
	r = r.WithContext(context.WithValue(r.Context(), keyKey{}, plain))
	if _, _, err := s.mcpCall(r, "retract_memory", json.RawMessage(`{"id":"`+id+`"}`)); err == nil {
		t.Fatal("plain seat retracted over MCP")
	}
	r = r.WithContext(context.WithValue(r.Context(), keyKey{}, full))
	if _, _, err := s.mcpCall(r, "retract_memory",
		json.RawMessage(`{"id":"`+id+`","reason":"renamed"}`)); err != nil {
		t.Fatalf("mcp retract: %v", err)
	}
}

// Restore and bulk retract over the admin API and MCP: full access only,
// bulk only under a confirmed scope and count, audited.
func TestFullSeatRestoresAndBulkRetractsMemory(t *testing.T) {
	e, _ := fullEngine(t)
	full := seatKey("f10001", "ada", "muse", Rights{Full: true, TaskUSD: 1, DayUSD: 5})
	plain := seatKey("p10001", "ada", "other", Rights{Memory: true, TaskUSD: 1, DayUSD: 5})
	s := &web{e: e}
	mux := http.NewServeMux()
	s.observeRoutes(mux)
	do := func(k APIKey, method, path, body string) (int, string) {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r = r.WithContext(context.WithValue(r.Context(), keyKey{}, k))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	id := seedFact(t, e, "ada", "t_seed", "Staging port is 8080.", "staging port", "8080")
	if code, body := do(full, "POST", "/api/v1/admin/memory/"+id+"/retract", `{"reason":"moved"}`); code != 200 {
		t.Fatalf("retract: %d %s", code, body)
	}
	if code, body := do(plain, "GET", "/api/v1/admin/memory?retracted=1", ""); code != 403 {
		t.Fatalf("plain seat listed retracted: %d %s", code, body)
	}
	if code, body := do(full, "GET", "/api/v1/admin/memory?retracted=1", ""); code != 200 ||
		!strings.Contains(body, id) || !strings.Contains(body, `"retracted_by":"agent:muse`) {
		t.Fatalf("retracted list: %d %s", code, body)
	}
	if code, body := do(plain, "POST", "/api/v1/admin/memory/"+id+"/restore", `{"reason":"undo"}`); code != 403 {
		t.Fatalf("plain seat restored: %d %s", code, body)
	}
	if code, body := do(full, "POST", "/api/v1/admin/memory/"+id+"/restore", `{"reason":"it was right"}`); code != 200 ||
		!strings.Contains(body, `"restored":true`) {
		t.Fatalf("restore: %d %s", code, body)
	}
	if code, body := do(full, "GET", "/api/v1/admin/memory?q=staging+port", ""); code != 200 ||
		!strings.Contains(body, id) {
		t.Fatalf("restored fact not searchable: %d %s", code, body)
	}
	// Bulk: wrong count refuses with the real count and takes nothing.
	seedFact(t, e, "ada", "t_seed", "QA marker one is zephyr1.", "qa marker one", "zephyr1")
	seedFact(t, e, "ada", "t_seed", "QA marker two is zephyr2.", "qa marker two", "zephyr2")
	if code, body := do(plain, "POST", "/api/v1/admin/memory/bulk-retract",
		`{"query":"qa","expected_count":2,"reason":"cleanup"}`); code != 403 {
		t.Fatalf("plain seat bulk-retracted: %d %s", code, body)
	}
	if code, body := do(full, "POST", "/api/v1/admin/memory/bulk-retract",
		`{"query":"qa","expected_count":186,"reason":"cleanup"}`); code != 409 ||
		!strings.Contains(body, "matches 2 records, not the expected 186") {
		t.Fatalf("bulk mismatch: %d %s", code, body)
	}
	if code, body := do(full, "GET", "/api/v1/admin/memory?q=qa+marker", ""); code != 200 ||
		!strings.Contains(body, "zephyr1") {
		t.Fatalf("refused bulk took something: %d %s", code, body)
	}
	if code, body := do(full, "POST", "/api/v1/admin/memory/bulk-retract",
		`{"query":"qa","expected_count":2,"reason":"cleanup"}`); code != 200 ||
		!strings.Contains(body, `"count":2`) {
		t.Fatalf("bulk confirmed: %d %s", code, body)
	}
	// MCP restore and bulk refuse a plain seat and work for a full one.
	r := httptest.NewRequest("POST", "/api/mcp", nil)
	r = r.WithContext(context.WithValue(r.Context(), keyKey{}, plain))
	if _, _, err := s.mcpCall(r, "restore_memory", json.RawMessage(`{"id":"`+id+`"}`)); err == nil {
		t.Fatal("plain seat restored over MCP")
	}
	if _, _, err := s.mcpCall(r, "retract_memory_bulk",
		json.RawMessage(`{"query":"staging","expected_count":1,"reason":"x"}`)); err == nil {
		t.Fatal("plain seat bulk-retracted over MCP")
	}
	r = r.WithContext(context.WithValue(r.Context(), keyKey{}, full))
	if _, _, err := s.mcpCall(r, "retract_memory_bulk",
		json.RawMessage(`{"ids":["`+id+`"],"expected_count":1,"reason":"moved again"}`)); err != nil {
		t.Fatalf("mcp bulk: %v", err)
	}
	if _, _, err := s.mcpCall(r, "restore_memory",
		json.RawMessage(`{"id":"`+id+`","reason":"undo"}`)); err != nil {
		t.Fatalf("mcp restore: %v", err)
	}
	evs, _ := e.store.Events("", 0, 0)
	var log strings.Builder
	for _, ev := range evs {
		log.Write(ev.Payload)
	}
	for _, want := range []string{"it was right", `"expected":2`, "bulk-retracted"} {
		if !strings.Contains(log.String(), want) {
			t.Fatalf("audit missing %q", want)
		}
	}
}

// In-task remember: this task is a source, half a subject/value pair is
// refused explicitly and stores nothing (it used to be silently dropped), a
// quoted correction supersedes, and a trusted task can retract and restore
// while an untrusted one cannot.
func TestRememberAndRetractInTask(t *testing.T) {
	e, _ := fullEngine(t)
	if err := e.commit(core.EvTaskCreated, "ada", "t_chat",
		core.Spec{Goal: "chat", Brief: "chat", Trusted: true, Capabilities: []string{"read", "work"}}); err != nil {
		t.Fatal(err)
	}
	chat, _ := e.Task("t_chat")
	call := func(task core.Task, tool, input string) (string, error) {
		return e.insideTool(context.Background(), task, core.Call{Tool: tool, Input: json.RawMessage(input)})
	}
	for _, input := range []string{
		`{"claim":"Ada likes the harbour light amber.","subject":"harbour light"}`,
		`{"claim":"Ada likes the harbour light amber.","value":"amber"}`,
	} {
		if _, err := call(chat, "remember", input); err == nil ||
			!strings.Contains(err.Error(), "subject and value go together") {
			t.Fatalf("half a pair accepted: %s %v", input, err)
		}
	}
	e.memory.Read(func(s *memory.State) error {
		if n := len(s.List(memory.Grant{Profile: "ada"})); n != 0 {
			t.Errorf("half a pair stored %d records", n)
		}
		return nil
	})
	out, err := call(chat, "remember", `{"claim":"Ada likes the harbour light amber.","subject":"harbour light","value":"amber"}`)
	if err != nil || !strings.HasPrefix(out, "remembered f_") {
		t.Fatalf("remember in task: %q %v", out, err)
	}
	e.memory.Read(func(s *memory.State) error {
		for _, r := range s.List(memory.Grant{Profile: "ada"}) {
			if r.Subject != "harbour light" || r.Value != "amber" {
				t.Errorf("both halves not stored: %+v", r)
			}
		}
		return nil
	})
	oldID := seedFact(t, e, "ada", "t_chat", "Staging port is 8080.", "staging port", "8080")
	out, err = call(chat, "remember", `{"claim":"Staging port is 9090.","subject":"staging port","value":"9090",`+
		`"quote":"the staging port is 9090 now, not 8080","corrects":"`+oldID+`"}`)
	if err != nil || !strings.Contains(out, "superseded "+oldID) {
		t.Fatalf("correction in task: %q %v", out, err)
	}
	e.memory.Read(func(s *memory.State) error {
		old, _ := s.Get(memory.Grant{Profile: "ada"}, oldID)
		if old.Superseded == "" || len(old.Conflicts) != 0 {
			t.Errorf("old fact not superseded: %+v", old)
		}
		return nil
	})
	// Unquoted correction refused in task too.
	if _, err := call(chat, "remember", `{"claim":"Staging port is 7070.","subject":"staging port",`+
		`"value":"7070","status":"corrected"}`); err == nil {
		t.Fatal("unquoted correction accepted in task")
	}
	// Retract: trusted yes, untrusted no.
	newID := seedFact(t, e, "ada", "t_chat", "Staging host is old.", "staging host", "old")
	if err := e.commit(core.EvTaskCreated, "ada", "t_plain",
		core.Spec{Goal: "plain", Brief: "plain"}); err != nil {
		t.Fatal(err)
	}
	plainTask, _ := e.Task("t_plain")
	if _, err := call(plainTask, "retract", `{"id":"`+newID+`","reason":"wrong"}`); err == nil {
		t.Fatal("untrusted task retracted memory")
	}
	if out, err := call(chat, "retract", `{"id":"`+newID+`","reason":"renamed"}`); err != nil ||
		!strings.HasPrefix(out, "retracted ") {
		t.Fatalf("trusted retract: %q %v", out, err)
	}
	// Restore: trusted yes, untrusted no, and recall answers again after.
	if _, err := call(plainTask, "restore", `{"id":"`+newID+`","reason":"undo"}`); err == nil {
		t.Fatal("untrusted task restored memory")
	}
	if out, err := call(chat, "recall", `{"query":"staging host old"}`); err != nil ||
		strings.Contains(out, newID) {
		t.Fatalf("retracted fact recalled in task: %q %v", out, err)
	}
	if out, err := call(chat, "restore", `{"id":"`+newID+`","reason":"it was right"}`); err != nil ||
		!strings.HasPrefix(out, "restored ") {
		t.Fatalf("trusted restore: %q %v", out, err)
	}
	if out, err := call(chat, "recall", `{"query":"staging host old"}`); err != nil ||
		!strings.Contains(out, newID) {
		t.Fatalf("restored fact not recalled in task: %q %v", out, err)
	}
	// Bulk in task: an unconfirmed count refuses whole, the confirmed one goes.
	seedFact(t, e, "ada", "t_chat", "QA marker one is zephyr1.", "qa marker one", "zephyr1")
	seedFact(t, e, "ada", "t_chat", "QA marker two is zephyr2.", "qa marker two", "zephyr2")
	if _, err := call(chat, "retract", `{"query":"qa","expected_count":1,"reason":"cleanup"}`); err == nil ||
		!strings.Contains(err.Error(), "matches 2 records, not the expected 1") {
		t.Fatalf("bulk with wrong count: %v", err)
	}
	if out, err := call(chat, "retract", `{"query":"qa","expected_count":2,"reason":"cleanup"}`); err != nil ||
		!strings.HasPrefix(out, "retracted 2 records") {
		t.Fatalf("bulk with confirmed count: %q %v", out, err)
	}
}

// A list a seat can check against what it asked for: next_run and the brief
// are in it without asking for "full", and a heartbeat keeps the brief it
// was given instead of dropping it on save.
func TestScheduleListShowsNextRunAndBrief(t *testing.T) {
	e, _ := fullEngine(t)
	full := seatKey("f10001", "ada", "muse", Rights{Full: true, TaskUSD: 1, DayUSD: 5})
	out, err := e.scheduleBySeat(full, "create", scheduleIn{Name: "watch", Cron: "0 3 * * *",
		Zone: "UTC", Kind: core.RunsHeartbeat, Goal: "Watch the harbour",
		Brief: json.RawMessage(`"Speak up if a task waits on me."`)})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(out)
	if !strings.Contains(string(b), `"next_run":"`) || !strings.Contains(string(b), "Watch the harbour") ||
		!strings.Contains(string(b), "Speak up if a task waits on me.") {
		t.Fatalf("create answer lacks next_run or the heartbeat brief: %s", b)
	}
	out, err = e.scheduleBySeat(full, "list", scheduleIn{})
	if err != nil {
		t.Fatal(err)
	}
	b, _ = json.Marshal(out)
	var list struct {
		Schedules []scheduleView `json:"schedules"`
	}
	if json.Unmarshal(b, &list) != nil {
		t.Fatal(string(b))
	}
	var watch *scheduleView
	for i := range list.Schedules {
		if list.Schedules[i].Name == "watch" {
			watch = &list.Schedules[i]
		}
	}
	if watch == nil || watch.NextRun == "" || !strings.HasSuffix(watch.NextRun, "T03:00:00Z") {
		t.Fatalf("list next_run: %s", b)
	}
	if sp, bad := core.ParseBrief(watch.Brief); len(bad) > 0 || sp.Goal != "Watch the harbour" {
		t.Fatalf("heartbeat brief not stored visibly: %s %v", watch.Brief, bad)
	}
	// Off means no next run, and observability shows next_run but not words.
	off := false
	if _, err := e.scheduleBySeat(full, "update", scheduleIn{ID: watch.ID, Enabled: &off}); err != nil {
		t.Fatal(err)
	}
	for _, s := range e.observabilityOf().Schedules {
		if s.ID == watch.ID && (s.NextRun != "" || len(s.Brief) > 0) {
			t.Fatalf("observability schedule: %+v brief %s", s, s.Brief)
		}
		if s.Name == "nightly" && s.NextRun == "" {
			t.Fatalf("observability lacks next_run: %+v", s)
		}
	}
	// A heartbeat brief that is not a brief is refused, not dropped.
	if _, err := e.SaveSchedule("ada", core.Schedule{Name: "bad", Cron: "0 3 * * *",
		Kind: core.RunsHeartbeat, Enabled: true, Brief: json.RawMessage(`{"goal":""}`)}); err == nil {
		t.Fatal("empty heartbeat brief accepted")
	}
}
