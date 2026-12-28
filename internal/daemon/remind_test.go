package daemon

import (
	"strings"
	"testing"
	"time"

	"zmora/internal/core"
	"zmora/internal/model"
)

func TestAReminderFromWhatAPersonTyped(t *testing.T) {
	now := at("2026-03-28T12:00:00Z") // 13:00 in Paris; the clocks go forward that night
	for _, c := range []struct {
		f    ReminderForm
		want string // when once, a cron line, or part of what is wrong
	}{
		{ReminderForm{Text: "a", Date: "2026-03-28", Time: "18:00", Zone: "Europe/Paris"}, "2026-03-28T17:00:00Z"},
		{ReminderForm{Text: "a", Date: "2026-03-29", Time: "18:00", Zone: "Europe/Paris"}, "2026-03-29T16:00:00Z"},
		{ReminderForm{Text: "a", Time: "13:30", Zone: "Europe/Paris"}, "2026-03-28T12:30:00Z"},
		{ReminderForm{Text: "a", Time: "12:30", Zone: "Europe/Paris"}, "2026-03-29T10:30:00Z"}, // tomorrow
		{ReminderForm{Text: "a", Time: "9:05", Days: "* * 1-5"}, "5 9 * * 1-5"},
		{ReminderForm{Text: "a", Date: "2026-03-28", Time: "12:59", Zone: "Europe/Paris"}, "has passed; it is now Saturday 28 March, 13:00 CET"},
		{ReminderForm{Text: "a", Date: "2026-02-30", Time: "09:00"}, "is not a date"},
		{ReminderForm{Text: "a", Date: "2026-04-01", Time: "9am"}, "is not a time"},
		{ReminderForm{Text: "a", Time: "09:00", Zone: "Paris"}, "is not a time zone"},
		{ReminderForm{Text: "a", Time: "09:00", Days: "* 2 *"}, "choose the days"},
		{ReminderForm{Text: " \n ", Time: "09:00"}, "what you want"},
	} {
		x, err := c.f.schedule(now)
		got := x.Once + x.Cron
		if err != nil {
			got = err.Error()
		}
		if got != c.want && (err == nil || !strings.Contains(got, c.want)) {
			t.Errorf("%+v: %q, want %q", c.f, got, c.want)
		}
	}
}

func TestALateReminderSaysWhenItWasFor(t *testing.T) {
	s, due := core.Schedule{Text: "call Ann", Zone: "Europe/Paris"}, at("2026-01-10T08:00:00Z")
	if got := says(s, due, due.Add(time.Minute)); got != "call Ann" {
		t.Error(got)
	}
	if got := says(s, due, due.Add(time.Hour)); got != "call Ann (this was for Saturday 10 January, 09:00 CET)" {
		t.Error(got)
	}
}

// They chose the hour themselves, so quiet hours and switched-off kinds do not hold it.
func TestAReminderComesInQuietHours(t *testing.T) {
	r, _ := settings(t)
	if err := r.UpdateTell("ada", 0, func(x *model.Notices) error {
		x.From, x.To, x.Zone, x.Off = "22:00", "07:00", "UTC", model.TellKinds
		return nil
	}, nil); err != nil {
		t.Fatal(err)
	}
	e := &Engine{cfg: Config{Settings: r}, tasks: map[string]core.Task{}}
	n := note(1, core.NoticeReminder, "", "2026-01-10T23:00:00Z")
	p, _ := r.Config().Person("ada")
	if !e.wants(p, n) || !e.quietUntil(p, n, at(n.TS)).IsZero() {
		t.Error("a reminder is held back")
	}
	if m := e.tellOf(n); m.Title != "Reminder" || m.Body != "text" || m.Path != "/schedules" {
		t.Errorf("%+v", m)
	}
	if e.zoneOf("ada") != "UTC" || zone("nowhere") != time.Local {
		t.Error("whose clock counts")
	}
}
