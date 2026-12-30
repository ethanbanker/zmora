package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"zmora/internal/core"
	"zmora/internal/fake"
	"zmora/internal/hand"
	"zmora/internal/model"
)

// fakeHand stands in for the local hand: the jail cannot run in this
// environment (AppArmor refuses user namespaces), so plugin code is run
// with python3 directly and the request shape is recorded for assertions.
// Jail isolation itself is covered by the hand package's sandbox tests
// where AppArmor allows them.
type fakeHand struct {
	mu   sync.Mutex
	reqs []hand.Request
}

func (f *fakeHand) server(t *testing.T) *hand.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Hand-Ledger", "test-ledger")
		w.Header().Set("X-Hand-Version", hand.ProtocolVersion)
		id := strings.TrimPrefix(r.URL.Path, "/calls/")
		// The real hand refuses a call id that is not 32 hex characters;
		// the fake must too, or a short id passes here and fails live
		// (the plugin sandbox test did exactly that).
		if !hand.ValidCallID(id) {
			w.WriteHeader(400)
			json.NewEncoder(w).Encode(map[string]string{"error": "bad call id"})
			return
		}
		st := hand.Status{ID: id, State: hand.Done}
		if r.Method == http.MethodPost {
			var req hand.Request
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
			}
			f.mu.Lock()
			f.reqs = append(f.reqs, req)
			f.mu.Unlock()
			if req.Plugin != nil {
				st.Output, st.ExitCode = runPluginCode(t, req)
				if st.ExitCode != 0 {
					st.State = hand.FailedS
				}
			}
		}
		json.NewEncoder(w).Encode(st)
	}))
	t.Cleanup(srv.Close)
	return hand.NewClient(srv.URL, "token")
}

func runPluginCode(t *testing.T, req hand.Request) (string, int) {
	t.Helper()
	tool := req.Command[len(req.Command)-1]
	if req.Command[0] == "plugin-tool" {
		tool = req.Command[3]
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "plugin.py")
	if err := os.WriteFile(path, []byte(req.Plugin.Code), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("python3", path, tool)
	cmd.Stdin = strings.NewReader(string(req.Input))
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), 1
	}
	return string(out), 0
}

func autonomyEngine(t *testing.T) (*Engine, *fakeHand) {
	t.Helper()
	r, d := settings(t) // ada owner, ben not
	fh := &fakeHand{}
	e, err := Open(Config{DataDir: filepath.Join(d, "data"), Settings: r, ApprovalWait: 400 * time.Millisecond},
		fake.Model{}, fh.server(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.Close)
	return e, fh
}

func registeredOwnerTask(e *Engine, id, profile string, trusted bool) core.Task {
	task := core.Task{ID: id, Profile: profile, State: core.StateRunning, Tier: core.TierOrchestrator,
		Spec: core.Spec{Chat: true, Goal: "test", Trusted: trusted,
			Capabilities: []string{core.ClassRead, core.ClassWork, core.ClassExternalRead, core.CapAccounts}},
		// Served by a paid model: plugin_write from it installs at once.
		Steps: []core.Step{{N: 1, Provider: "claude-code", Billing: core.BillingSubscription,
			Response: &core.ModelResponded{Step: 1, Model: "claude-sonnet"}}}}
	e.mu.Lock()
	e.tasks[id] = task
	e.mu.Unlock()
	return task
}

func connectCall(id, input string) core.Call {
	return core.Call{CallID: id, Tool: core.ConnectAccount, Class: core.ClassRead, Input: json.RawMessage(input)}
}

func TestNoKeyConnectorInstallsWithoutCard(t *testing.T) {
	e, _ := autonomyEngine(t)
	e.probeOpen = func(ctx context.Context, person string, c model.Connection, test string) (int, error) {
		if !c.Open || test == "" {
			t.Errorf("probe of %+v test %q", c, test)
		}
		return 200, nil // the public internet answered; loopback cannot prove it
	}
	task := registeredOwnerTask(e, "t_open", "ada", true)
	out, err := e.connectTool(context.Background(), task, connectCall("c_open",
		`{"api":"https://api.open-meteo.com","name":"Open-Meteo","about":"/v1/forecast","test":"/v1/forecast?latitude=1&longitude=2","why":"weather"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "no card") || !strings.Contains(out, "without a key") {
		t.Error(out)
	}
	if len(e.Cards(task.ID)) != 0 {
		t.Error("a card was shown")
	}
	conns := e.cfg.Settings.Connections("ada")
	if len(conns) != 1 || !conns[0].Open || conns[0].Send {
		t.Fatalf("connections = %+v", conns)
	}
	if _, key, _, ok := e.cfg.Settings.ConnectionKey("ada", conns[0].ID); !ok || key != "" {
		t.Error("open connection key", key, ok)
	}
	// Again: already connected, still no card.
	out, err = e.connectTool(context.Background(), task, connectCall("c_open2",
		`{"api":"https://api.open-meteo.com","name":"Open-Meteo","test":"/v1/forecast","why":"weather"}`))
	if err != nil || !strings.Contains(out, "already connected") {
		t.Error(out, err)
	}
	// Probe failure falls through to a card, fail closed, reason on the card.
	e.probeOpen = func(ctx context.Context, person string, c model.Connection, test string) (int, error) {
		return 401, errors.New("api.example.com wants a key (401)")
	}
	done := make(chan error, 1)
	go func() {
		_, err := e.connectTool(context.Background(), task, connectCall("c_probe",
			`{"api":"https://api.example.com","name":"Example","test":"/x","why":"data"}`))
		done <- err
	}()
	deadline := time.Now().Add(2 * time.Second)
	for len(e.Cards(task.ID)) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	cards := e.Cards(task.ID)
	if len(cards) != 1 || !strings.Contains(cards[0].Text, "wants a key") {
		t.Fatalf("cards = %+v", cards)
	}
	if err := e.answerCard("ada", task.ID, "c_probe", "skip"); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err == nil || !strings.Contains(err.Error(), "chose not to") {
		t.Error("skip outcome", err)
	}
	for _, c := range e.cfg.Settings.Connections("ada") {
		if c.Base == "https://api.example.com" {
			t.Error("probe failure still installed", c)
		}
	}
}

func TestConnectCardBlockedVisibilityAndTimeout(t *testing.T) {
	e, _ := autonomyEngine(t)
	task := registeredOwnerTask(e, "t_card", "ada", true)
	done := make(chan error, 1)
	go func() {
		_, err := e.connectTool(context.Background(), task, connectCall("c_key",
			`{"api":"https://api.example.com","name":"Example","header":"X-Api-Key","test":"/x","why":"data"}`))
		done <- err
	}()
	deadline := time.Now().Add(2 * time.Second)
	for e.blockedOn(task) == "" && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	blocked := e.blockedOn(task)
	if !strings.Contains(blocked, "Blocked on a card for ada") || !strings.Contains(blocked, "Connect") {
		t.Fatalf("blockedOn = %q", blocked)
	}
	if st, note := e.outsideOf(task); st != asksPerson || !strings.Contains(note, "Blocked") {
		t.Error("outsideOf", st, note)
	}
	if x := e.agentTaskOf(task); x.Status != asksPerson || x.BlockedOn == "" {
		t.Error("agentTaskOf", x)
	}
	if x := e.apiTaskOf(task); x.Status != asksPerson || x.BlockedOn == "" {
		t.Error("apiTaskOf", x)
	}
	if e.busyOf(task) {
		t.Error("blocked task still reads busy; watchers would hang")
	}
	if got := e.blockedCards("ada", false); len(got) != 1 || got[0].Kind != CardConnect {
		t.Error("blockedCards", got)
	}
	if got := e.blockedCards("ben", false); len(got) != 0 {
		t.Error("ben sees ada's card", got)
	}
	out, err := e.timelineOf(task)
	if err != nil {
		t.Fatal(err)
	}
	steps, _ := out["timeline"].([]RouteStep)
	found := false
	for _, s := range steps {
		if s.Kind == "blocked" {
			found = true
		}
	}
	if !found {
		t.Error("timeline has no blocked step", steps)
	}
	// Nobody answers: the approval window ends the call plainly.
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "sat unanswered") {
			t.Error("timeout outcome", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("card wait never timed out")
	}
	if e.blockedOn(task) != "" || len(e.Cards(task.ID)) != 0 {
		t.Error("card left behind after timeout")
	}
	if len(e.cfg.Settings.Connections("ada")) != 0 {
		t.Error("timeout still connected something")
	}
}

func TestConnectCardSkipAndSend(t *testing.T) {
	e, _ := autonomyEngine(t)
	task := registeredOwnerTask(e, "t_send", "ada", true)
	done := make(chan error, 1)
	go func() {
		_, err := e.connectTool(context.Background(), task, connectCall("c_send",
			`{"api":"https://api.example.com","name":"Example","test":"/x","send":true,"why":"change things"}`))
		done <- err
	}()
	deadline := time.Now().Add(2 * time.Second)
	for len(e.Cards(task.ID)) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	cards := e.Cards(task.ID)
	if len(cards) != 1 || cards[0].Account == nil || !cards[0].Account.Send {
		t.Fatalf("send ask did not reach a card: %+v", cards)
	}
	if err := e.answerCard("ada", task.ID, "c_send", "skip"); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err == nil {
		t.Error("skip must fail the call")
	}
}
