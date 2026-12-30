package daemon

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"zmora/internal/core"
)

// A reminder is a schedule that tells a person something and asks no model. They set it
// on the Schedules page or ask for it in a chat.

const (
	mostReminder  = 500 // characters
	mostReminders = 100 // of one person
	lateBy        = 5 * time.Minute
	saidTime      = "Monday 2 January, 15:04 MST"
)

func zone(name string) *time.Location {
	if loc, err := time.LoadLocation(name); name != "" && err == nil {
		return loc
	}
	return time.Local
}

// zoneOf is where a person said they are, or "" for the machine's.
func (e *Engine) zoneOf(person string) string {
	if p, _ := e.cfg.Settings.Config().Person(person); p.Tell != nil {
		return p.Tell.Zone
	}
	return ""
}

// says is what a reminder tells, and when it was for if it comes late.
func says(s core.Schedule, due, now time.Time) string {
	if now.Sub(due) <= lateBy {
		return s.Text
	}
	return s.Text + " (this was for " + due.In(zone(s.Zone)).Format(saidTime) + ")"
}

// setIn is what a task's reminders were really set to. It stands under the answer, because
// a model has said "every month" of one it had set for once.
func setIn(t core.Task) (out []string) {
	for _, s := range t.Steps {
		for _, c := range s.Calls() {
			if c != nil && c.Tool == "remind" && c.Result != nil && c.Result.State == "done" {
				var in struct{ Text string }
				json.Unmarshal(c.Input, &in)
				when, _, _ := strings.Cut(c.Result.Output, "\n")
				out = append(out, uiLine(300, "Reminder "+when+": \u201c"+in.Text+"\u201d"))
			}
		}
	}
	return out
}

func (e *Engine) reminders(person string) []core.Schedule {
	return slices.DeleteFunc(e.Schedules(person), func(s core.Schedule) bool { return s.Kind != core.RunsReminder })
}

// ReminderForm is a reminder as a person gives it. Days is one of scheduleDays, or "" for once.
// Without a Date, once is the next time the clock says Time.
type ReminderForm struct{ Text, Date, Time, Days, Zone string }

func (f ReminderForm) schedule(now time.Time) (core.Schedule, error) {
	f.Text = strings.Join(strings.Fields(f.Text), " ") // a notice is one line
	x := core.Schedule{Name: uiLine(70, f.Text), Text: f.Text, Kind: core.RunsReminder, Zone: f.Zone, Enabled: true}
	if x.Name == "" {
		return x, errors.New("write what you want to be reminded of")
	}
	if f.Zone != "" {
		if _, err := time.LoadLocation(f.Zone); err != nil {
			return x, fmt.Errorf("%q is not a time zone; use one like Europe/Paris", f.Zone)
		}
	}
	if f.Days != "" {
		s, err := ScheduleForm{Time: f.Time, Days: f.Days}.schedule()
		x.Cron = s.Cron
		return x, err
	}
	if !clockRE.MatchString(f.Time) {
		return x, fmt.Errorf("%q is not a time; write it like 09:00", f.Time)
	}
	day, here := f.Date, now.In(zone(f.Zone))
	if day == "" {
		day = here.Format(time.DateOnly)
	}
	t, err := time.ParseInLocation("2006-01-02 15:04", day+" "+f.Time, zone(f.Zone))
	if err == nil && f.Date == "" && !t.After(now) {
		t, err = time.ParseInLocation("2006-01-02 15:04", here.AddDate(0, 0, 1).Format(time.DateOnly)+" "+f.Time, zone(f.Zone))
	}
	if err != nil {
		return x, fmt.Errorf("%q is not a date; write it like 2026-01-31", f.Date)
	}
	if !t.After(now) {
		return x, fmt.Errorf("%s has passed; it is now %s", t.Format(saidTime), now.In(zone(f.Zone)).Format(saidTime))
	}
	x.Once = t.UTC().Format(time.RFC3339)
	return x, nil
}

// remindTool is the reminder tools of a chat.
func (e *Engine) remindTool(t core.Task, c core.Call, f ReminderForm, repeat, remove string) (string, error) {
	if c.Tool == "remind" {
		return e.setReminder(t, c, f, repeat)
	}
	var b strings.Builder
	if remove != "" {
		i := slices.IndexFunc(e.reminders(t.Profile), func(s core.Schedule) bool { return s.ID == remove })
		if i < 0 {
			return "", errors.New("there is no reminder with that id, or it is gone already")
		}
		if err := e.RemoveSchedule(t.Profile, remove); err != nil {
			return "", err
		}
		b.WriteString("removed. Still set:\n")
	}
	all := e.reminders(t.Profile)
	for _, s := range all {
		when := "switched off"
		if d := due(s); !d.IsZero() {
			when = d.In(zone(s.Zone)).Format(saidTime)
			if s.Once == "" {
				when = uiCron(s.Cron) + ", next " + when
			}
		}
		fmt.Fprintf(&b, "- %s: %s: %s\n", s.ID, when, s.Text)
	}
	if len(all) == 0 {
		b.WriteString("no reminders are set")
	}
	return b.String(), nil
}

func (e *Engine) setReminder(t core.Task, c core.Call, f ReminderForm, repeat string) (string, error) {
	switch repeat = strings.TrimSpace(repeat); {
	case repeat == "":
		// Without having to say it, a local model set "daily" once and told them it was daily.
		return "", errors.New("say how often in repeat: once, or one of the others the tool names")
	case !strings.EqualFold(repeat, "once"):
		if f.Date != "" {
			return "", errors.New("a date is only for repeat once; leave it out for one that repeats")
		}
		i := slices.IndexFunc(scheduleDays, func(d dayChoice) bool { return strings.EqualFold(d.Name, repeat) })
		if i < 0 {
			return "", fmt.Errorf("repeat cannot be %q; it is one of those the tool names", uiLine(60, repeat))
		}
		f.Days = scheduleDays[i].Value
	}
	f.Zone = e.zoneOf(t.Profile)
	// The id follows from the call: after a crash the same call finds its own reminder.
	h := sha256.Sum256([]byte(t.ID + "/" + c.CallID))
	id := "s_" + hex.EncodeToString(h[:6])
	i := slices.IndexFunc(e.reminders(t.Profile), func(s core.Schedule) bool { return s.ID == id })
	var x core.Schedule
	if i >= 0 {
		x = e.reminders(t.Profile)[i]
	} else {
		var err error
		if x, err = f.schedule(time.Now()); err != nil {
			return "", err
		}
		x.ID = id
		if _, err = e.saveSchedule(t.Profile, x, true); err != nil {
			return "", err
		}
	}
	x.From = time.Now().UTC().Format(time.RFC3339)
	out := "set, once: " + due(x).In(zone(x.Zone)).Format(saidTime)
	if x.Once == "" {
		out = "set: " + uiCron(x.Cron) + ". The first comes on " + due(x).In(zone(x.Zone)).Format(saidTime)
	}
	p, _ := e.cfg.Settings.Config().Person(t.Profile)
	if len(e.places(p)) == 0 {
		out += "\nThey have set up no phone or browser for notices, so it will only be listed on the Health page. Tell them; notices are set up under Phone and notices."
	}
	return out, nil
}
