package daemon

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"zmora/internal/core"
	"zmora/internal/cron"
	"zmora/internal/store"
)

func newID(prefix string) string {
	b := make([]byte, 6)
	rand.Read(b)
	return prefix + hex.EncodeToString(b)
}

// observeSchedule folds schedule events. Needs mu.
func (e *Engine) observeSchedule(ev core.Event) {
	switch ev.Type {
	case core.EvScheduleSaved:
		var s core.Schedule
		json.Unmarshal(ev.Payload, &s)
		old := e.schedules[s.ID]
		s.Profile, s.From = ev.Profile, ev.TS // a change does not make up for the past
		s.LastRun, s.LastTask, s.LastOutcome, s.LastKey = old.LastRun, old.LastTask, old.LastOutcome, old.LastKey
		e.schedules[s.ID] = s
	case core.EvScheduleRemoved:
		var s core.Schedule
		json.Unmarshal(ev.Payload, &s)
		delete(e.schedules, s.ID)
	case core.EvScheduleRan:
		var r core.ScheduleRan
		json.Unmarshal(ev.Payload, &r)
		if s, ok := e.schedules[r.ID]; ok {
			s.From, s.LastRun, s.LastOutcome = ev.TS, ev.TS, r.Skipped
			s.LastKey = cmp.Or(r.Key, core.RunKey(r.ID, r.Due))
			if r.TaskID != "" {
				s.LastTask = r.TaskID
			}
			if e.schedules[r.ID] = s; s.Once != "" {
				delete(e.schedules, r.ID)
			}
		}
	}
}

// Schedules lists one person's schedules, or everyone's for "".
func (e *Engine) Schedules(profile string) []core.Schedule {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := []core.Schedule{}
	for _, s := range e.schedules {
		if profile == "" || s.Profile == profile {
			out = append(out, s)
		}
	}
	slices.SortFunc(out, func(a, b core.Schedule) int { return strings.Compare(a.Profile+a.Name+a.ID, b.Profile+b.Name+b.ID) })
	return out
}

// SaveSchedule adds or changes a schedule. The brief has to be one that would be
// accepted now, so that a mistake shows today and not at night.
func (e *Engine) SaveSchedule(profile string, s core.Schedule) (string, error) {
	return e.saveSchedule(profile, s, s.ID == "")
}

func (e *Engine) saveSchedule(profile string, s core.Schedule, fresh bool) (string, error) {
	if s.Name = strings.TrimSpace(s.Name); profile == "" || s.Name == "" || utf8.RuneCountInString(s.Name) > 80 {
		return "", errors.New("a schedule needs a name of at most 80 characters")
	}
	s.Profile = profile
	if s.Kind != core.RunsReminder {
		s.Text = "" // Once is any kind's: a task can be due one time too
	}
	if s.Once != "" {
		if t, err := time.Parse(time.RFC3339, s.Once); err != nil {
			return "", errors.New("once is a time like 2026-01-31T09:00:00Z")
		} else if fresh && !t.After(time.Now()) {
			return "", errors.New("that time has passed")
		}
		s.Cron = ""
	} else if _, err := parsedCron(s.Cron, s.Zone); err != nil {
		return "", err
	}
	switch s.Kind {
	case core.RunsReminder:
		if s.Brief = nil; strings.TrimSpace(s.Text) == "" || utf8.RuneCountInString(s.Text) > mostReminder {
			return "", fmt.Errorf("a reminder says something, in at most %d characters", mostReminder)
		}
		if err := noKeys(s.Text); err != nil {
			return "", err
		}
	case core.RunsHeartbeat:
		// A heartbeat's brief is its person's words for what to watch. The
		// counted summary does not run it, but it is kept and shown, never
		// silently dropped: what was asked for must be readable back.
		if len(s.Brief) > 0 {
			sp, bad := core.ParseBrief(s.Brief)
			if err := noKeys(sp.Goal, sp.Brief); err != nil {
				return "", err
			}
			if len(bad) == 0 && (strings.TrimSpace(sp.Goal) == "" || strings.TrimSpace(sp.Brief) == "") {
				bad = []string{"brief: a heartbeat brief needs a goal and words"}
			}
			if len(bad) > 0 {
				return "", BriefError(bad)
			}
		}
	case core.RunsMemory, core.RunsTrouble:
		s.Brief = nil
	case core.RunsTask:
		sp, bad := core.ParseBrief(s.Brief)
		if err := noKeys(sp.Goal, sp.Brief); err != nil {
			return "", err
		}
		if len(bad) == 0 {
			bad = core.Validate(e.scheduled(profile, sp), true)
		}
		if len(bad) > 0 {
			return "", BriefError(bad)
		}
	default:
		return "", fmt.Errorf("unknown kind %q", s.Kind)
	}
	e.admission.Lock()
	defer e.admission.Unlock()
	if fresh {
		// A caller-named id that is already somebody's schedule must not
		// replace it: the fold keys schedules by id alone.
		if s.ID != "" {
			if _, taken := e.scheduleByID(s.ID); taken {
				return "", errors.New("there is already a schedule with that id")
			}
		}
		s.ID = cmp.Or(s.ID, newID("s_"))
		if s.Kind == core.RunsReminder && len(e.reminders(profile)) >= mostReminders {
			return "", fmt.Errorf("there are %d reminders already; remove one first", mostReminders)
		}
	} else if !slices.ContainsFunc(e.Schedules(profile), func(o core.Schedule) bool { return o.ID == s.ID }) {
		return "", errors.New("unknown schedule")
	}
	return s.ID, e.commit(core.EvScheduleSaved, profile, "", s)
}

func (e *Engine) RemoveSchedule(profile, id string) error {
	e.admission.Lock()
	defer e.admission.Unlock()
	for _, s := range e.Schedules(profile) {
		if s.ID == id {
			return e.commit(core.EvScheduleRemoved, s.Profile, "", map[string]string{"id": id})
		}
	}
	return errors.New("unknown schedule")
}

// scheduled: nobody waits for it, so it goes on the board.
func (e *Engine) scheduled(profile string, sp core.Spec) core.Spec {
	sp.Lifetime = core.Board
	return e.normal(profile, sp)
}

// RunNow runs a schedule once, besides its regular times.
func (e *Engine) RunNow(profile, id string) error {
	if e.Halted() != nil {
		return errHalted
	}
	for _, s := range e.Schedules(profile) {
		if s.ID == id {
			return e.runSchedule(s, time.Now())
		}
	}
	return errors.New("unknown schedule")
}

// parsedCron caches parsed expressions: due is asked every second for every
// schedule, and parsing reloads the time zone each time.
var cronCache = struct {
	sync.Mutex
	by map[string]cron.Expr
}{by: map[string]cron.Expr{}}

func parsedCron(expr, zone string) (cron.Expr, error) {
	key := expr + "\x00" + zone
	cronCache.Lock()
	x, ok := cronCache.by[key]
	cronCache.Unlock()
	if ok {
		return x, nil
	}
	x, err := cron.Parse(expr, zone)
	if err != nil {
		return x, err
	}
	cronCache.Lock()
	if len(cronCache.by) >= 256 {
		cronCache.by = map[string]cron.Expr{}
	}
	cronCache.by[key] = x
	cronCache.Unlock()
	return x, nil
}

func due(s core.Schedule) time.Time {
	if s.Once != "" && s.Enabled {
		return at(s.Once)
	}
	x, err := parsedCron(s.Cron, s.Zone)
	if err != nil || !s.Enabled {
		return time.Time{}
	}
	return x.Next(at(s.From))
}

func (e *Engine) runSchedules(ctx context.Context) error {
	return every(ctx, time.Second, func(context.Context) error {
		for _, s := range e.Schedules("") {
			if s.Kind != core.RunsReminder && e.Halted() != nil {
				continue // runs once after the resume
			}
			// However many were missed while this was off, it runs once.
			if d := due(s); !d.IsZero() && !time.Now().Before(d) {
				if err := e.runSchedule(s, d); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// windowOf is the due window a run at when belongs to: the most recent cron
// due time at or before it (cron.Prev), or the one time of a Once schedule.
// A late run, a restart and a repeated RunNow in the same window all name
// the same window, so its key dedupes them.
func windowOf(s core.Schedule, when time.Time) time.Time {
	if s.Once != "" {
		return at(s.Once)
	}
	if x, err := parsedCron(s.Cron, s.Zone); err == nil {
		if w := x.Prev(when); !w.IsZero() {
			return w
		}
	}
	return when
}

func (e *Engine) runSchedule(s core.Schedule, due time.Time) error {
	window := windowOf(s, due)
	ran := core.ScheduleRan{ID: s.ID, Due: window.UTC().Format(time.RFC3339)}
	ran.Key = core.RunKey(s.ID, ran.Due)
	if s.LastKey == ran.Key {
		// This window already ran: a repeat (restart, ticker, RunNow) is a
		// no-op, recorded as skipped rather than fanning out again.
		ran.Skipped = "already ran for this window"
		return e.commit(core.EvScheduleRan, s.Profile, "", ran)
	}
	if s.Kind == core.RunsReminder {
		ran.Reminds = says(s, due, time.Now())
		return e.commit(core.EvScheduleRan, s.Profile, "", ran)
	}
	if s.Kind == core.RunsHeartbeat {
		h, err := e.heartbeat(s)
		if err != nil {
			return err
		}
		if err := e.commit(core.EvHeartbeat, s.Profile, "", h); err != nil {
			return err
		}
		return e.commit(core.EvScheduleRan, s.Profile, "", ran)
	}
	if last, ok := e.Task(s.LastTask); ok && !core.Settled(last) {
		ran.Skipped = "the one before is still going"
		return e.commit(core.EvScheduleRan, s.Profile, "", ran)
	}
	if s.Kind == core.RunsMemory || s.Kind == core.RunsTrouble {
		var err error
		if s.Kind == core.RunsMemory {
			ran.TaskID, err = e.startMemory(s.Profile, s.ID, ran.Due)
		} else {
			ran.TaskID, err = e.startTrouble(s.Profile, core.ScheduleTaskID(s.ID, ran.Due, 0))
		}
		var refused BriefError
		if errors.As(err, &refused) {
			ran.TaskID, ran.Skipped = "", err.Error()
		} else if err != nil {
			return err
		} else if ran.TaskID == "" {
			ran.Skipped = map[string]string{core.RunsMemory: "nothing new to read", core.RunsTrouble: "nothing went wrong twice"}[s.Kind]
			if s.Kind == core.RunsMemory && e.does(s.Profile, core.RoleMemory) {
				ran.Skipped = cmp.Or(short(e.unfitNow(s.Profile, core.RoleMemory), 300), ran.Skipped)
			}
		}
		return e.commit(core.EvScheduleRan, s.Profile, "", ran)
	}
	// The id follows from the due time, so a crash between the two events cannot
	// start it twice.
	id := core.ScheduleTaskID(s.ID, ran.Due, 0)
	if _, exists := e.Task(id); !exists {
		sp, _ := core.ParseBrief(s.Brief)
		err := e.create(s.Profile, id, e.scheduled(s.Profile, sp), e.closed(s.Profile, sp))
		var refused BriefError
		if errors.As(err, &refused) {
			ran.Skipped = err.Error()
			return e.commit(core.EvScheduleRan, s.Profile, "", ran)
		} else if err != nil {
			return err
		}
	}
	ran.TaskID = id
	return e.commit(core.EvScheduleRan, s.Profile, "", ran)
}

func (e *Engine) heartbeat(s core.Schedule) (core.Heartbeat, error) {
	h := core.Heartbeat{}
	for _, t := range e.Tasks() {
		if t.Profile != s.Profile {
			continue
		}
		recent := s.LastRun == "" || t.UpdatedAt > s.LastRun
		switch {
		case t.State == core.StateWaiting:
			h.Approvals++
			h.Needs = append(h.Needs, t.ID+" "+t.UpdatedAt)
		case t.State == core.StateBlocked && core.Settled(t):
			h.Decisions++
			h.Needs = append(h.Needs, t.ID+" "+t.UpdatedAt)
		case t.Held != "":
			h.Held++
		case t.State == core.StateRunning:
			h.Running++
		case t.State == core.StateQueued:
			h.Queued++
		case t.State == core.StateDone && recent:
			h.Done++
		case t.State == core.StateFailed && recent:
			h.Failed++
		}
	}
	for _, p := range e.model.Statuses() {
		if p.Owner != s.Profile {
			continue
		}
		if ends := at(p.Expires); p.State == "signed-out" {
			h.Warnings = append(h.Warnings, p.Name+" does not work: "+p.Detail)
		} else if !ends.IsZero() && time.Until(ends) < expiryWarning {
			h.Warnings = append(h.Warnings, p.Name+" needs a new sign-in before "+ends.Local().Format("Jan 2 15:04"))
		}
	}
	e.mu.Lock()
	for r, to := range e.routes {
		if tier, ok := strings.CutPrefix(r, s.Profile+"/"); ok {
			h.Warnings = append(h.Warnings, "the "+core.WorkName(tier)+" is on its fallback "+to)
		}
	}
	e.mu.Unlock()
	var err error
	if h.SpentUSD, err = e.store.Spent(s.Profile, "", ""); err != nil {
		return h, err
	}
	if h.SpentEstimated, err = e.store.SpentEstimated(s.Profile); err != nil {
		return h, err
	}
	// Today's saved figure, labelled as what it is: list price against
	// the yardstick, not money paid or returned (see core.Heartbeat).
	nowLocal := time.Now()
	midnight := time.Date(nowLocal.Year(), nowLocal.Month(), nowLocal.Day(), 0, 0, 0, 0, nowLocal.Location())
	if saved, err := e.saved(func(t core.Task) bool {
		return t.Profile == s.Profile && t.CreatedAt >= stamp(midnight)
	}); err == nil && saved.Tasks > 0 {
		h.SavedUSD, h.SavedTasks, h.SavedAgainst = saved.USD, saved.Tasks, saved.Against()
	}
	cfg := e.cfg.Settings.Config()
	// A knowledge base whose folder is gone (its mount did not come up)
	// is said here, not discovered by a task that needed a note: work
	// goes on, but nothing reads or writes notes until it is back, and
	// an empty folder in its place would quietly take the writes.
	if person, ok := cfg.Person(s.Profile); ok && person.Notes != nil && person.Notes.Folder != "" {
		kb := e.knowledgeBase(s.Profile, person.Notes.Folder, person.Notes.Changelog, len(person.Notes.Private))
		if w := kbWarning(kb); w != "" {
			h.Warnings = append(h.Warnings, w)
		}
		if kb.State == "ok" {
			// A note claiming an old Zmora version is wrong wherever it
			// is read from; say so here, once per note, until it is fixed.
			for _, s := range e.kbStaleNotes(s.Profile, time.Now()) {
				if len(s.Claims) > 0 {
					h.Warnings = append(h.Warnings, "knowledge base note "+s.Path+" is stale: "+s.why()+"; kb_update can fix it with evidence")
				}
			}
		}
	}
	day := time.Now().Format("Jan 2")
	h.CapUSD = cfg.DailyUSD[s.Profile]
	h.LogMB = float64(e.logBytes()) / 1e6
	if h.CapUSD > 0 && h.SpentUSD >= mostSpent*h.CapUSD {
		h.Warnings = append(h.Warnings, fmt.Sprintf("most of today's budget is used (%s)", day))
	}
	for tier, ch := range cfg.Chains[s.Profile] {
		if ch.DailyUSD <= 0 {
			continue
		}
		used, err := e.store.Spent(s.Profile, "", tier)
		if err != nil {
			return h, err
		}
		if used >= mostSpent*ch.DailyUSD {
			h.Warnings = append(h.Warnings, fmt.Sprintf("most of today's limit for the %s is used (%s)", core.WorkName(tier), day))
		}
	}
	slices.Sort(h.Warnings)
	h.Needs = append(h.Needs, h.Warnings...)
	fallbacks, err := e.store.SpentOnFallbacks(s.Profile)
	if err != nil {
		return h, err
	}
	if fallbacks > 0 {
		// The sum grows all day; the need is named by the day alone, so it is said once.
		cost := fmt.Sprintf("$%.2f", fallbacks)
		if fallbacks < 0.005 {
			cost = "less than a cent"
		}
		h.Warnings = append(h.Warnings, fmt.Sprintf("fallbacks have cost %s today (%s)", cost, day))
		h.Needs = append(h.Needs, "fallbacks cost money ("+day+")")
	}

	last, err := e.lastHeartbeat(s.Profile)
	if err != nil {
		return h, err
	}
	now := time.Now()
	h = since(last, h, now)
	monday := now.AddDate(0, 0, -(int(now.Weekday())+6)%7)
	if h.Monday = monday.Format(time.DateOnly); last.Monday != "" && last.Monday != h.Monday {
		rows, err := e.store.Costs()
		if err != nil {
			return h, err
		}
		h.Week = weekText(rows, s.Profile, monday.AddDate(0, 0, -7).Format(time.DateOnly), h.Monday)
	}
	return h, nil
}

// remindAfter is a little under a day, so that a daily heartbeat reminds.
const remindAfter = 20 * time.Hour

// since compares a heartbeat with the one before: what was said is not said again
// until something new needs a person or the reminder is due.
func since(last, h core.Heartbeat, now time.Time) core.Heartbeat {
	if len(h.Needs) == 0 {
		return h
	}
	told, err := time.Parse(time.RFC3339, last.Told)
	fresh := slices.ContainsFunc(h.Needs, func(n string) bool { return !slices.Contains(last.Needs, n) })
	if h.Again = err == nil && !fresh && now.Sub(told) < remindAfter; h.Again {
		h.Told = last.Told
	} else {
		h.Told = now.UTC().Format(time.RFC3339)
	}
	return h
}

// mostSpent is the share of a day's budget at which a person hears of it.
const mostSpent = 0.8

func (e *Engine) lastHeartbeat(profile string) (h core.Heartbeat, err error) {
	ev, ok, err := e.store.Last(core.EvHeartbeat, profile)
	if err != nil || !ok {
		return h, err
	}
	return h, json.Unmarshal(ev.Payload, &h)
}

// weekText is a person's use of models from one day up to another, in a sentence.
func weekText(rows []store.CostRow, profile, from, to string) string {
	calls, tokens, free, usd := 0, 0, 0, 0.0
	for _, r := range rows {
		if r.Profile != profile || r.Day < from || r.Day >= to {
			continue
		}
		calls, tokens = calls+r.Calls, tokens+r.TokensIn+r.TokensOut
		switch r.Billing {
		case "free":
			free += r.TokensIn + r.TokensOut
		case "metered":
			usd += r.CostUSD
		}
	}
	if calls == 0 {
		return "Last week: no model was used."
	}
	return fmt.Sprintf("Last week: %d model calls, %d%% of the tokens on providers that cost nothing, $%.2f paid by use.", calls, 100*free/max(1, tokens), usd)
}

func (e *Engine) logBytes() (n int64) {
	for _, f := range []string{"zmora.db", "zmora.db-wal"} {
		if fi, err := os.Stat(filepath.Join(e.cfg.DataDir, f)); err == nil {
			n += fi.Size()
		}
	}
	return n
}

// kbWarning is the heartbeat's words for a knowledge base folder that is
// not ok. Each state gets its own words, matching platform's state word:
// empty (the unmounted-share split-brain), missing, not_a_folder and
// unreadable are different problems with different fixes, and lumping
// them as "not there or cannot be read" hid which one it was.
func kbWarning(kb kbView) string {
	switch kb.State {
	case "ok", "":
		return ""
	case "empty":
		// Not missing and not fine: an unmounted share leaves an
		// empty folder that quietly takes writes (split-brain).
		return "the knowledge base folder " + kb.Folder + " is empty; if it should have notes in it, its mount is not up and anything written now lands in the empty folder instead of the real knowledge base"
	case "missing":
		return "the knowledge base folder " + kb.Folder + " is missing; notes are unavailable until its mount is back, and nothing should write notes into a new folder in its place"
	case "not_a_folder":
		return "the knowledge base path " + kb.Folder + " is not a folder; notes are unavailable until it points at the real folder again"
	case "unreadable":
		return "the knowledge base folder " + kb.Folder + " is there but unreadable; notes are unavailable until it can be read again"
	default:
		return "the knowledge base folder " + kb.Folder + " is " + kb.State + "; notes are unavailable until it is back"
	}
}
