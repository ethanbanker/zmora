package daemon

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
	_ "time/tzdata"

	"zmora/internal/core"
	"zmora/internal/learn"
	"zmora/internal/model"
)

func task(id, state string, ran time.Duration) core.Task {
	t := core.Task{ID: id, Profile: "ada", State: state, CreatedAt: "2026-01-10T20:00:00Z", UpdatedAt: at("2026-01-10T20:00:00Z").Add(ran).Format(time.RFC3339)}
	t.Spec.Goal = "Pay the " + id
	return t
}

func note(seq int64, kind, id, ts string) NoticeItem {
	n := NoticeItem{TS: ts}
	n.Seq, n.Kind, n.Profile, n.TaskID, n.Text = seq, kind, "ada", id, "text"
	return n
}

func TestWhoIsToldWhat(t *testing.T) {
	r, _ := settings(t)
	e := &Engine{cfg: Config{Settings: r}, learned: learn.NewState(), tasks: map[string]core.Task{
		"long": task("long", core.StateDone, 2*time.Minute), "short": task("short", core.StateDone, 5*time.Second),
		"bad": task("bad", core.StateFailed, time.Second), "waits": task("waits", core.StateWaiting, 0), "said": task("said", core.StateDone, time.Hour)}}
	const now = "2026-01-10T21:00:00Z"
	all := map[string]NoticeItem{
		"asks": note(1, core.EvApprovalRequested, "waits", now), "failed": note(2, hookEnded, "bad", now),
		"done": note(3, hookEnded, "long", now), "short": note(4, hookEnded, "short", now),
		"checks": note(5, core.EvHeartbeat, "", now), "paid": note(6, core.EvFallback, "", now), "login": note(7, core.EvAuthFailed, "", now)}
	check := func(what, want string) {
		t.Helper()
		p, _ := r.Config().Person("ada")
		var got []string
		for _, k := range strings.Fields("asks failed done short checks paid login") {
			if e.wants(p, all[k]) {
				got = append(got, k)
			}
		}
		if s := strings.Join(got, " "); s != want {
			t.Errorf("%s: %q, want %q", what, s, want)
		}
	}
	check("before they set anything up", "asks failed checks paid login")
	set := func(off ...string) {
		t.Helper()
		if err := r.UpdateTell("ada", 0, func(x *model.Notices) error { x.Off = off; return nil }, nil); err != nil {
			t.Fatal(err)
		}
	}
	set()
	check("all on", "asks failed done checks paid login")
	set(model.TellKinds...)
	check("all off: only a paid stand-in, which nobody can hide", "paid")
	if e.settled(all["asks"]) || !e.settled(note(8, core.EvApprovalRequested, "said", now)) {
		t.Error("an answered question is told, or an open one is not")
	}
	m := e.tellOf(all["asks"])
	if m.Title != "Needs your yes or no" || m.Body != "Pay the waits" || m.Path != "/tasks/waits#ask" || !m.Urgent {
		t.Errorf("%+v", m)
	}
}

func TestQuietHoursHoldAndThenTellOnce(t *testing.T) {
	r, _ := settings(t)
	var sent []string
	fails := false
	old := tellHTTP.Transport
	tellHTTP.Transport = trip(func(q *http.Request) (*http.Response, error) {
		if fails {
			return &http.Response{StatusCode: 500, Body: http.NoBody}, nil
		}
		b, _ := io.ReadAll(q.Body)
		var x struct{ Title, Message string }
		err := json.Unmarshal(b, &x)
		sent = append(sent, x.Title+": "+x.Message)
		return &http.Response{StatusCode: 200, Body: http.NoBody}, err
	})
	t.Cleanup(func() { tellHTTP.Transport = old })
	if err := r.SetNtfy("ada", "https://ntfy.sh/very-secret-topic", false, 0); err != nil {
		t.Fatal(err)
	}
	if err := r.UpdateTell("ada", 0, func(x *model.Notices) error {
		x.From, x.To, x.Zone = "22:00", "07:00", "UTC"
		return nil
	}, nil); err != nil {
		t.Fatal(err)
	}
	e := &Engine{cfg: Config{Settings: r}, learned: learn.NewState(), tasks: map[string]core.Task{"waits": task("waits", core.StateWaiting, 0)}}
	var held []NoticeItem
	for i := range 4 {
		held = append(held, note(int64(i+1), core.EvAuthFailed, "", "2026-01-10T23:00:00Z"))
	}
	held = append(held, note(9, core.EvApprovalRequested, "waits", "2026-01-10T23:30:00Z"), note(10, core.EvAuthFailed, "", "2026-01-11T07:30:00Z"))
	if got := e.tellHeld(context.Background(), held, at("2026-01-11T03:00:00Z")); len(got) != 0 || len(sent) != 0 {
		t.Fatalf("told at night: %v %v", got, sent)
	}
	morning := at("2026-01-11T07:31:00Z")
	fails = true
	if got := e.tellHeld(context.Background(), held, morning); len(got) != 0 {
		t.Fatalf("counted as told, but it did not go out: %v", got)
	}
	fails = false
	got := e.tellHeld(context.Background(), held, morning)
	if len(sent) != 1 || sent[0] != "While it was quiet: 1 needs your yes or no, 4 stopped or went wrong." || len(got) != 5 || !got[9]["ntfy"] || got[10] != nil {
		t.Fatalf("%q %v", sent, got)
	}
	p, _ := r.Config().Person("ada")
	if e.quietUntil(p, held[4], at("2026-01-11T03:00:00Z")).IsZero() {
		t.Error("a question got through though they did not allow it")
	}
	p.Tell.AsksAnyway = true
	if !e.quietUntil(p, held[4], at("2026-01-11T03:00:00Z")).IsZero() || e.quietUntil(p, held[0], at("2026-01-11T03:00:00Z")).IsZero() {
		t.Error("only questions get through")
	}
}

func TestACodeWorksThreeTimesAndForOnePerson(t *testing.T) {
	var c codes
	first := c.make("ada")
	code := c.make("ada")
	if _, ok := c.use(first); ok {
		t.Error("the older code still works")
	}
	for i := range 4 {
		who, ok := c.use(" " + strings.ToLower(code) + " ")
		if ok != (i < 3) || ok && who != "ada" {
			t.Errorf("time %d: %q %v", i+1, who, ok)
		}
	}
	for _, s := range []string{"", "-", "AAAA-AAAA"} {
		if _, ok := c.use(s); ok {
			t.Errorf("%q opened it", s)
		}
	}
	code = c.make("ben")
	for _, x := range c.by {
		x.until = time.Now().Add(-time.Second)
	}
	if _, ok := c.use(code); ok {
		t.Error("an old code works")
	}
}
