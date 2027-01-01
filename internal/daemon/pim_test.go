package daemon

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"zmora/internal/core"
	"zmora/internal/model"
)

func pimTask(profile string, caps ...string) core.Task {
	return core.Task{ID: "t1", Profile: profile, Tier: core.TierOrchestrator,
		Spec: core.Spec{Chat: true, Trusted: true, Capabilities: caps}}
}

func TestPIMConnectAndTools(t *testing.T) {
	e, _ := autonomyEngine(t) // ada owner, ben not, local fake hand
	r := e.cfg.Settings
	probed := 0
	e.probePIMFn = func(ctx context.Context, c model.Connection, key string) error {
		probed++
		if key != "apppassword" {
			return errors.New("wrong app password")
		}
		return nil
	}
	s := &web{e: e}
	ada, _ := r.Config().Person("ada")
	form := func(values url.Values) *http.Request {
		req, _ := http.NewRequest("POST", "/accounts", strings.NewReader(values.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.ParseForm()
		return req
	}
	// A wrong app password is refused before anything is saved.
	_, err := s.addAccount(form(url.Values{"kind": {"gmail"}, "user": {"ada@example.com"}, "key": {"nope"}}), ada)
	if err == nil || len(r.Connections("ada")) != 0 {
		t.Fatalf("wrong password connected: %v", err)
	}
	// Gmail app passwords are shown in groups; spaces are not part of it.
	p, err := s.addAccount(form(url.Values{"kind": {"gmail"}, "user": {"ada@example.com"}, "key": {"app pass word"}}), ada)
	if err != nil || !p.TestOK {
		t.Fatalf("connect gmail: %v %+v", err, p)
	}
	conns := r.Connections("ada")
	if len(conns) != 1 || conns[0].Speaks != model.SpeaksMail || conns[0].Base != "imaps://imap.gmail.com:993" ||
		conns[0].SendBase != "smtps://smtp.gmail.com:465" || conns[0].User != "ada@example.com" || conns[0].Send {
		t.Fatalf("connection: %+v", conns)
	}
	if _, key, _, ok := r.ConnectionKey("ada", conns[0].ID); !ok || key != "apppassword" {
		t.Fatalf("key kept: %q %v", key, ok)
	}
	if probed != 2 {
		t.Fatalf("probed %d times, want 2 (refused, then connected)", probed)
	}

	task := pimTask("ada", core.CapAccounts)
	// Connected to read only: sending says how to allow it, and the
	// account lookup itself is what refuses, before any network.
	if _, err := e.pimTool(context.Background(), task, "email_send", pimIn{To: "jo@example.com", Subject: "x", Body: "y"}); err == nil ||
		!strings.Contains(err.Error(), "read only") {
		t.Errorf("send from read-only: %v", err)
	}
	// Ben has no mail account, and ada's is not his.
	if _, err := e.pimTool(context.Background(), pimTask("ben", core.CapAccounts), "email_search", pimIn{}); err == nil ||
		!strings.Contains(err.Error(), "no mail account is connected for ben") {
		t.Errorf("other person's mail: %v", err)
	}
	// No calendar yet: the error names the connect path.
	if _, err := e.pimTool(context.Background(), task, "calendar_list", pimIn{}); err == nil ||
		!strings.Contains(err.Error(), "connect_account") {
		t.Errorf("no calendar: %v", err)
	}
	// connector_list names it without the password.
	task.Spec.Capabilities = append(task.Spec.Capabilities, core.ClassExternalWrite)
	e.tasks = map[string]core.Task{"t1": task}
	list, err := e.connectorListTool(task)
	if err != nil || !strings.Contains(list, "Gmail") || strings.Contains(list, "apppassword") {
		t.Errorf("connector_list: %s %v", list, err)
	}
}

func TestPIMFormValidation(t *testing.T) {
	// Another server, named as people write it.
	c, _, err := AccountForm{Kind: "mail", Base: "mail.example.com:993", SendBase: "mail.example.com:465", User: "ada@example.com"}.connection(false)
	if err != nil || c.Base != "imaps://mail.example.com:993" || c.SendBase != "smtps://mail.example.com:465" {
		t.Fatalf("custom mail: %+v %v", c, err)
	}
	// Unencrypted to a public server is refused at save time by check.
	r, _ := settings(t)
	bad := model.Connection{ID: "mail", Name: "Mail", Kind: "mail", Speaks: model.SpeaksMail,
		Base: "imap://mail.example.com:143", User: "ada@example.com", Added: "2027-01-01T00:00:00Z"}
	if err := r.Connect("ada", bad, "apppassword"); err == nil {
		t.Error("plain imap to a public server was saved")
	}
	// At home is an owner's to allow.
	if _, _, err := (AccountForm{Kind: "calendar", Base: "http://nas.local:5000", User: "ada", Local: true}).connection(false); err == nil {
		t.Error("non-owner connected a local calendar")
	}
	c, _, err = AccountForm{Kind: "calendar", Base: "http://nas.local:5000", User: "ada", Local: true}.connection(true)
	if err != nil || !c.Local || c.Speaks != model.SpeaksCalDAV {
		t.Fatalf("owner local calendar: %+v %v", c, err)
	}
	if err := r.Connect("ada", c, "apppassword"); err != nil {
		t.Fatalf("save local calendar: %v", err)
	}
}

func TestPIMGatingAndCards(t *testing.T) {
	// Without the accounts capability the tools refuse and say why.
	task := pimTask("ada", "read", "work")
	task.Tools = append(core.PIMTools("mail", true), core.PIMTools("caldav", true)...)
	task.Tools = append(task.Tools, core.PIMTools("carddav", false)...)
	if why := core.ToolProblem(task, "email_search"); !strings.Contains(why, "accounts capability") {
		t.Errorf("no accounts capability: %q", why)
	}
	task.Spec.Capabilities = append(task.Spec.Capabilities, core.CapAccounts)
	for _, tool := range []string{"email_search", "email_read", "email_send", "calendar_list", "calendar_create", "contacts_search"} {
		if why := core.ToolProblem(task, tool); why != "" {
			t.Errorf("%s refused for an accounts task: %q", tool, why)
		}
	}
	// Sending and creating card even in a trusted task; reading does not.
	for tool, card := range map[string]bool{"email_search": false, "email_read": false, "email_send": true, "calendar_list": false, "calendar_create": true, "contacts_search": false} {
		class := core.ClassExternalRead
		if card {
			class = core.ClassExternalWrite
		}
		if got := core.CallNeedsApproval(task, core.ToolRequested{Tool: tool, Class: class}); got != card {
			t.Errorf("%s card=%v, want %v", tool, got, card)
		}
	}
	// A helper without the grant in its brief gets none of it.
	helper := pimTask("ada", "read", "work", "external-read", "external-write")
	helper.Tools = task.Tools
	helper.Spec.ParentID = "parent"
	helper.Spec.Chat = false
	if why := core.ToolProblem(helper, "email_search"); why == "" {
		t.Error("helper without accounts grant could search mail")
	}
}

func TestPIMConnectToolAlreadyConnected(t *testing.T) {
	e, _ := autonomyEngine(t)
	r := e.cfg.Settings
	c := model.Connection{ID: "gmail", Name: "Gmail", Kind: "gmail", Speaks: model.SpeaksMail,
		Base: "imaps://imap.gmail.com:993", SendBase: "smtps://smtp.gmail.com:465",
		User: "ada@example.com", Added: "2027-01-01T00:00:00Z"}
	if err := r.Connect("ada", c, "apppassword"); err != nil {
		t.Fatal(err)
	}
	task := pimTask("ada", core.CapConnect)
	out, err := e.connectTool(context.Background(), task, connectCall("c1", `{"service":"gmail","why":"read mail"}`))
	if err != nil || !strings.Contains(out, "email_search") || strings.Contains(out, "email_send") {
		t.Fatalf("connect_tool read-only: %s %v", out, err)
	}
}
