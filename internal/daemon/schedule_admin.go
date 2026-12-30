package daemon

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"zmora/internal/core"
)

// Schedules for an owner's full-access seat: the same create, change, run and
// remove the Schedules page offers a person, over the admin API and MCP, so a
// seat never needs a web session for them. Plain seats and a non-owner's full
// seat are refused, and revoking Full revokes this on the next request,
// because the key is looked up every time. Every change is put in the record
// with the seat's name.

var (
	errFullOnly   = errors.New("this is for an owner's full-access seat; an owner can give full access under People")
	errNoSchedule = errors.New("there is no such schedule")
)

// scheduleIn is a schedule as a seat gives it. Brief is the task's brief in
// words, or a whole brief object; Spec is that object under its own name.
// Fields left out of a change keep the schedule's own values.
type scheduleIn struct {
	Profile  string          `json:"profile"`
	ID       string          `json:"id"`
	Name     string          `json:"name"`
	Cron     string          `json:"cron"`
	Zone     string          `json:"zone"`
	Kind     string          `json:"kind"` // task | reminder | heartbeat | memory | trouble
	Text     string          `json:"text"` // a reminder's words
	Once     string          `json:"once"` // one due time, RFC 3339, instead of cron
	Enabled  *bool           `json:"enabled"`
	Goal     string          `json:"goal"`
	Brief    json.RawMessage `json:"brief"`
	Spec     json.RawMessage `json:"spec"`
	Schedule *scheduleIn     `json:"schedule"` // {"profile": ..., "schedule": {...}} also works
	Full     bool            `json:"full"`     // accepted; lists always carry briefs now
}

func (in scheduleIn) unwrap() scheduleIn {
	if in.Schedule != nil {
		inner := *in.Schedule
		inner.Profile = cmp.Or(inner.Profile, in.Profile)
		return inner
	}
	return in
}

// scheduleViewOf is a schedule as the admin API and MCP show it: whole,
// brief and reminder text included, because a seat that may change a
// schedule must be able to see what it holds — a list without the brief
// (or without next_run) cannot be checked against what was asked for.
// Observability blanks the words again; see observabilityOf.
func scheduleViewOf(s core.Schedule) scheduleView {
	return scheduleView{ID: s.ID, Person: s.Profile, Name: s.Name, Cron: s.Cron, Zone: s.Zone,
		Kind: s.Kind, Enabled: s.Enabled, Once: s.Once, NextRun: stamp(due(s)),
		LastRun: s.LastRun, LastTask: s.LastTask, LastOutcome: s.LastOutcome,
		Text: s.Text, Brief: s.Brief}
}

func (e *Engine) scheduleByID(id string) (core.Schedule, bool) {
	for _, s := range e.Schedules("") {
		if s.ID == id {
			return s, true
		}
	}
	return core.Schedule{}, false
}

// scheduleBySeat does one schedule action for a full-access seat and audits it.
func (e *Engine) scheduleBySeat(k APIKey, action string, in scheduleIn) (any, error) {
	if !e.fullSeat(k) {
		return nil, errFullOnly
	}
	in = in.unwrap()
	switch action {
	case "list":
		out := []scheduleView{}
		for _, s := range e.Schedules(in.Profile) {
			out = append(out, scheduleViewOf(s))
		}
		return map[string]any{"schedules": out}, nil
	case "run", "remove":
		s, ok := e.scheduleByID(in.ID)
		if !ok {
			return nil, errNoSchedule
		}
		var err error
		if action == "run" {
			err = e.RunNow(s.Profile, s.ID)
		} else {
			err = e.RemoveSchedule(s.Profile, s.ID)
		}
		if err != nil {
			return nil, err
		}
		e.noteChange(k.Person, "the agent %s %s schedule %s (%s) of %s", k.Name,
			map[string]string{"run": "ran", "remove": "removed"}[action], s.ID, s.Name, s.Profile)
		out := map[string]any{"id": s.ID, "ran": true}
		if action == "remove" {
			out = map[string]any{"id": s.ID, "removed": true}
		} else if now, ok := e.scheduleByID(s.ID); ok {
			out["last_task"], out["last_outcome"] = now.LastTask, now.LastOutcome
		}
		return out, nil
	case "create", "update", "save":
		profile := cmp.Or(in.Profile, k.Person)
		base := core.Schedule{Enabled: true}
		if in.ID != "" {
			old, ok := e.scheduleByID(in.ID)
			if !ok {
				return nil, errNoSchedule
			}
			if in.Profile != "" && in.Profile != old.Profile {
				return nil, fmt.Errorf("schedule %s is %s's, not %s's", in.ID, old.Profile, in.Profile)
			}
			base, profile = old, old.Profile
		}
		if people := e.cfg.Settings.Config().People; len(people) > 0 {
			if _, ok := e.cfg.Settings.Config().Person(profile); !ok {
				return nil, fmt.Errorf("there is nobody called %s here", profile)
			}
		}
		base.Name = cmp.Or(strings.TrimSpace(in.Name), base.Name,
			uiLine(79, in.Goal), uiLine(79, in.Text))
		base.Cron = cmp.Or(strings.TrimSpace(in.Cron), base.Cron)
		base.Zone = cmp.Or(strings.TrimSpace(in.Zone), base.Zone)
		base.Kind = cmp.Or(strings.TrimSpace(in.Kind), base.Kind)
		base.Text = cmp.Or(strings.TrimSpace(in.Text), base.Text)
		if in.Once != "" {
			base.Once, base.Cron = strings.TrimSpace(in.Once), ""
		} else if in.Cron != "" {
			base.Once = ""
		}
		if in.Enabled != nil {
			base.Enabled = *in.Enabled
		}
		if base.Kind == "" {
			base.Kind = core.RunsTask
			if base.Text != "" {
				base.Kind = core.RunsReminder
			}
		}
		if err := in.briefInto(&base); err != nil {
			return nil, err
		}
		id, err := e.SaveSchedule(profile, base)
		if err != nil {
			return nil, err
		}
		verb := "made"
		if in.ID != "" {
			verb = "changed"
		}
		e.noteChange(k.Person, "the agent %s %s schedule %s (%s) of %s", k.Name, verb, id, base.Name, profile)
		saved, _ := e.scheduleByID(id)
		return map[string]any{"id": id, "schedule": scheduleViewOf(saved)}, nil
	}
	return nil, errors.New("action is list, create, update, run or remove")
}

// briefInto puts the task brief a seat gave into the schedule: a whole brief
// object as it is, or goal and brief in words with the usual defaults.
func (in scheduleIn) briefInto(s *core.Schedule) error {
	raw := in.Spec
	if len(raw) == 0 {
		raw = in.Brief
	}
	if len(raw) > 0 {
		var words string
		if json.Unmarshal(raw, &words) != nil {
			s.Brief = raw // a brief object; SaveSchedule checks it
			return nil
		}
		if strings.TrimSpace(words) != "" || in.Goal != "" {
			return in.wordsInto(s, words)
		}
		return nil
	}
	if in.Goal != "" {
		return in.wordsInto(s, "")
	}
	return nil
}

func (in scheduleIn) wordsInto(s *core.Schedule, words string) error {
	goal := cmp.Or(strings.TrimSpace(in.Goal), s.Name)
	sp := core.Spec{Goal: goal, Brief: cmp.Or(strings.TrimSpace(words), goal),
		Tier: core.TierAuto, Lifetime: core.Board, Scope: []string{"."},
		Output: core.ReadOnly, ChangesNothing: true,
		Verification: byEye, Capabilities: []string{"read", "work", "memory"}}
	b, err := json.Marshal(sp)
	s.Brief = b
	return err
}

func (s *web) scheduleAdminRoutes(m *http.ServeMux) {
	do := func(action string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			var in scheduleIn
			if r.Method != http.MethodGet {
				b, ok := body(w, r)
				if !ok {
					return
				}
				if len(b) > 0 && json.Unmarshal(b, &in) != nil {
					refuse(w, 400, `the body is JSON like {"name": "nightly", "cron": "0 3 * * *", "kind": "task", "goal": "...", "brief": "..."}`)
					return
				}
			}
			if id := r.PathValue("id"); id != "" {
				in.ID = id
			}
			if r.URL.Query().Get("profile") != "" {
				in.Profile = r.URL.Query().Get("profile")
			}
			in.Full = in.Full || r.URL.Query().Get("full") == "1"
			out, err := s.e.scheduleBySeat(usedKey(r), action, in)
			switch {
			case errors.Is(err, errFullOnly):
				refuse(w, 403, err.Error())
			case errors.Is(err, errNoSchedule):
				refuse(w, 404, err.Error())
			case err != nil:
				refuse(w, 409, err.Error())
			default:
				reply(w, 200, out)
			}
		}
	}
	m.HandleFunc("GET /api/v1/admin/schedules", do("list"))
	m.HandleFunc("POST /api/v1/admin/schedules", do("create"))
	m.HandleFunc("POST /api/v1/admin/schedules/{id}", do("update"))
	m.HandleFunc("POST /api/v1/admin/schedules/{id}/run", do("run"))
	m.HandleFunc("POST /api/v1/admin/schedules/{id}/remove", do("remove"))
	m.HandleFunc("DELETE /api/v1/admin/schedules/{id}", do("remove"))
}
