package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"zmora/internal/core"
	"zmora/internal/fake"
)

// rung is what people were reminded of, in order.
func (r *rig) rung() (out []string) {
	for _, ev := range r.events(core.EvScheduleRan) {
		var p core.ScheduleRan
		if json.Unmarshal(ev.Payload, &p); p.Reminds != "" {
			out = append(out, p.Reminds)
		}
	}
	return out
}

func (r *rig) reminders() (out []core.Schedule) {
	call(r.data, "GET", "/people/ada/schedules", nil, &out)
	return out
}

func TestAReminderRingsOnceAlsoOverACrash(t *testing.T) {
	r := newPhase2(t)
	r.signIn()
	soon := func(in time.Duration, text string) {
		t.Helper()
		x := core.Schedule{Name: text, Text: text, Kind: core.RunsReminder, Once: time.Now().Add(in).UTC().Format(time.RFC3339), Enabled: true}
		if err := call(r.data, "POST", "/schedules", map[string]any{"profile": "ada", "schedule": x}, &struct{ ID string }{}); err != nil {
			t.Fatal(err)
		}
	}
	soon(2*time.Second, "feed the cat")
	r.until(10*time.Second, "the reminder", func() bool { return len(r.rung()) == 1 })
	soon(3*time.Second, "water the plants") // due while it is down
	kill9(r.daemon)
	time.Sleep(4 * time.Second)
	r.startDaemon()
	r.until(10*time.Second, "the one missed", func() bool { return len(r.rung()) == 2 })
	kill9(r.daemon)
	r.startDaemon()
	time.Sleep(2500 * time.Millisecond)
	if got := strings.Join(r.rung(), "; "); got != "feed the cat; water the plants" {
		t.Errorf("told: %s", got)
	}
	if len(r.reminders()) != 0 {
		t.Error("one that rang is still listed")
	}
	if ts := r.all(); len(ts) != 0 {
		t.Errorf("a reminder started %d tasks", len(ts))
	}
	past := core.Schedule{Name: "x", Text: "x", Kind: core.RunsReminder, Once: "2020-01-01T00:00:00Z", Enabled: true}
	if err := call(r.data, "POST", "/schedules", map[string]any{"profile": "ada", "schedule": past}, nil); err == nil || !strings.Contains(err.Error(), "has passed") {
		t.Errorf("one for a time that passed: %v", err)
	}
}

func TestWhatHoldsAReminderAndWhatDoesNot(t *testing.T) {
	r := newPhase2(t)
	r.signIn()
	save := func(text string, once time.Time) error {
		x := core.Schedule{Name: "x", Text: text, Kind: core.RunsReminder, Once: once.UTC().Format(time.RFC3339), Enabled: true}
		return call(r.data, "POST", "/schedules", map[string]any{"profile": "ada", "schedule": x}, &struct{ ID string }{})
	}
	// The emergency stop ends work. A reminder is none.
	if err := call(r.data, "POST", "/halt", core.Halted{By: "ada", Reason: "test"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := save("feed the cat", time.Now().Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	r.until(10*time.Second, "the reminder", func() bool { return len(r.rung()) == 1 })

	later := time.Now().Add(1000 * time.Hour)
	if err := save("use ghp_"+strings.Repeat("aB3", 12), later); err == nil {
		t.Error("a key was kept in a reminder")
	}
	if err := save(strings.Repeat("é", 501), later); err == nil {
		t.Error("one that is too long was kept")
	}
	for i := range 100 {
		if err := save(strings.Repeat("é", 500), later); err != nil {
			t.Fatal(i, err)
		}
	}
	if err := save("one more", later); err == nil || !strings.Contains(err.Error(), "remove one first") {
		t.Errorf("the hundred and first: %v", err)
	}
}

func remind(tool string, kv ...string) core.Action {
	in := map[string]string{}
	for i := 0; i < len(kv); i += 2 {
		in[kv[i]] = kv[i+1]
	}
	b, _ := json.Marshal(in)
	return core.Action{Kind: core.ActTool, Tool: tool, Input: b}
}

func TestRemindersInAChatAndOnThePage(t *testing.T) {
	r := newPhase2(t)
	ada := r.signIn()
	done := r.settled(ada.said(nil, turnsJSON(
		fake.Turn{Action: remind("remind", "text", "call the <b>dentist</b>", "time", "09:00", "date", "2099-01-31", "repeat", "once")},
		fake.Turn{Action: remind("remind", "text", "bins out", "time", "19:30", "repeat", "every thursday")},
		fake.Turn{Action: remind("remind", "text", "never", "time", "19:30", "repeat", "every other day")},
		fake.Turn{Action: remind("remind", "text", "never", "time", "19:30")}, // how often is not guessed
		answer("Both come every single day."))).ID)
	if done.State != core.StateDone {
		t.Fatalf("%s %s %v", done.State, done.Detail, done.Refused)
	}
	all := r.reminders()
	if len(all) != 2 || all[0].Cron != "30 19 * * 4" || !strings.HasPrefix(all[1].Once, "2099-01-31T") {
		t.Fatalf("%+v", all)
	}
	// Whatever the model says of them, the page says what they are, and only of those set.
	if s := words(ada.get("/c/" + done.ID)); !strings.Contains(s, "Reminder set, once: Saturday 31 January, 09:00") ||
		!strings.Contains(s, "Reminder set: Every Thursday at 19:30. The first comes on Thursday") || strings.Contains(s, "\u201cnever") {
		t.Errorf("the chat: %s", s)
	}
	page := ada.get("/schedules")
	if s := words(page); !strings.Contains(s, "Every Thursday at 19:30") || !strings.Contains(s, "Once") || strings.Contains(page, "<b>dentist") {
		t.Errorf("the page: %s", s)
	}
	r.settled(ada.said(&done, turnsJSON(fake.Turn{Action: remind("reminders", "remove", all[0].ID)}, answer("Gone."))).ID)
	if all = r.reminders(); len(all) != 1 || all[0].Cron != "" {
		t.Fatalf("after removing one: %+v", all)
	}
	// On the page: a mistake keeps what was typed.
	code, bad := ada.post("/reminders", map[string][]string{"text": {"pay rent"}, "time": {"08:00"}, "date": {"2020-01-01"}, "zone": {"UTC"}})
	if code != 409 || !strings.Contains(words(bad), "has passed") || !strings.Contains(bad, `value="pay rent"`) {
		t.Errorf("%d %s", code, words(bad))
	}
	if s := words(ada.must("/reminders", "text", "pay rent", "time", "08:00", "days", "1 * *", "zone", "Europe/Paris")); !strings.Contains(s, "pay rent") {
		t.Errorf("not listed: %s", s)
	}
	// Work that no person speaks to has no such tool.
	sp := plain(core.TierOrchestrator, core.Board)
	if p := core.ToolProblem(core.Task{Tier: core.TierOrchestrator, Spec: sp}, "remind"); p == "" {
		t.Error("a task on the board may set reminders")
	}
	sp.Chat, sp.Agent = true, &core.ByAgent{}
	if p := core.ToolProblem(core.Task{Tier: core.TierOrchestrator, Spec: sp}, "remind"); p == "" {
		t.Error("an outside agent may set reminders")
	}
}
