package daemon

import (
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"zmora/internal/core"
	"zmora/internal/model"
)

type CreateRequest struct {
	Profile string          `json:"profile"`
	Spec    json.RawMessage `json:"spec"`
}

func reply(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func refuse(w http.ResponseWriter, code int, msg string) {
	reply(w, code, map[string]string{"error": msg})
}

// act decodes a request, does it, and reports a refusal as such.
func act[T any](do func(*http.Request, T) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in T
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20))
		d.DisallowUnknownFields()
		if err := d.Decode(&in); err != nil {
			refuse(w, 400, err.Error())
			return
		}
		out, err := do(r, in)
		if err != nil {
			refuse(w, 409, err.Error())
			return
		}
		reply(w, 200, out)
	}
}

// API is served on a unix socket only the daemon's user can open.
func (e *Engine) API() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /tasks", func(w http.ResponseWriter, r *http.Request) {
		var req CreateRequest
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20))
		d.DisallowUnknownFields()
		if err := d.Decode(&req); err != nil {
			refuse(w, 400, err.Error())
			return
		}
		id, err := e.Create(req.Profile, req.Spec)
		if err != nil {
			refuse(w, 400, err.Error())
			return
		}
		reply(w, 200, map[string]string{"id": id})
	})
	mux.HandleFunc("GET /tasks", func(w http.ResponseWriter, r *http.Request) { reply(w, 200, e.Tasks()) })
	mux.HandleFunc("GET /tasks/{id}", func(w http.ResponseWriter, r *http.Request) {
		if t, ok := e.Task(r.PathValue("id")); ok {
			reply(w, 200, t)
		} else {
			refuse(w, 404, "unknown task")
		}
	})
	mux.HandleFunc("POST /tasks/{id}/resolve", func(w http.ResponseWriter, r *http.Request) {
		var p core.Resolved
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&p); err != nil {
			refuse(w, 400, err.Error())
			return
		}
		p.Agent = "" // only an agent's own key says that
		if err := e.Resolve(r.Context(), r.PathValue("id"), p); err != nil {
			refuse(w, 409, err.Error())
			return
		}
		reply(w, 200, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /tasks/{id}/decide", act(func(r *http.Request, d Decision) (any, error) {
		return nil, e.Decide(r.PathValue("id"), d)
	}))
	mux.HandleFunc("POST /tasks/{id}/kill", act(func(r *http.Request, k core.Killed) (any, error) {
		return nil, e.Kill(r.PathValue("id"), k)
	}))
	mux.HandleFunc("POST /halt", act(func(r *http.Request, h core.Halted) (any, error) {
		n, err := e.Halt(r.Context(), h.By, h.Reason)
		return map[string]int{"stopped": n}, err
	}))
	mux.HandleFunc("POST /resume", act(func(r *http.Request, h core.Halted) (any, error) { return nil, e.Resume(h.By) }))
	mux.HandleFunc("GET /halted", func(w http.ResponseWriter, r *http.Request) { reply(w, 200, e.Halted()) })
	mux.HandleFunc("GET /notices", func(w http.ResponseWriter, r *http.Request) { reply(w, 200, e.Notices()) })
	mux.HandleFunc("GET /events", func(w http.ResponseWriter, r *http.Request) {
		after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
		var evs []core.Event
		var err error
		if t, ok := e.Task(r.URL.Query().Get("task")); ok {
			evs, err = e.EventsOf(t)
			evs = slices.DeleteFunc(evs, func(ev core.Event) bool { return ev.Seq <= after })
		} else {
			evs, err = e.store.Events(r.URL.Query().Get("task"), after, 0)
		}
		if err != nil {
			refuse(w, 500, err.Error())
			return
		}
		reply(w, 200, evs)
	})
	mux.HandleFunc("GET /providers", func(w http.ResponseWriter, r *http.Request) { reply(w, 200, e.model.Statuses()) })
	mux.HandleFunc("POST /providers/check", func(w http.ResponseWriter, r *http.Request) {
		before := map[string]model.Status{}
		for _, s := range e.model.Statuses() {
			before[s.ID] = s
		}
		after := e.model.CheckAll(r.Context())
		if err := e.recordAccounts(before, after); err != nil {
			reply(w, 500, map[string]string{"error": err.Error()})
			return
		}
		reply(w, 200, after)
	})
	mux.HandleFunc("GET /people", func(w http.ResponseWriter, r *http.Request) {
		names := []string{}
		for _, p := range e.cfg.Settings.Config().People {
			names = append(names, p.Name)
		}
		reply(w, 200, names)
	})
	mux.HandleFunc("GET /site", func(w http.ResponseWriter, r *http.Request) { reply(w, 200, e.cfg.Settings.Config().Public()) })
	mux.HandleFunc("POST /site", act(func(r *http.Request, in struct {
		Address string
		Open    bool
		Agents  *bool
	}) (any, error) {
		err := e.SetSite(machine, in.Address, in.Open)
		if err == nil && in.Agents != nil {
			err = e.SetSiteAgents(machine, *in.Agents)
		}
		return e.cfg.Settings.Config().Public(), err
	}))
	mux.HandleFunc("POST /agents", act(func(r *http.Request, in AgentAsk) (any, error) {
		if e.agentAt == nil {
			return nil, errors.New("the web page is not on, and agents come in there")
		}
		return e.agentAt(in)
	}))
	mux.HandleFunc("POST /work", act(func(r *http.Request, in WorkAsk) (any, error) {
		if e.workAt == nil {
			return nil, errors.New("the web page is not on, and agents come in there")
		}
		return e.workAt(in)
	}))
	mux.HandleFunc("GET /invites", func(w http.ResponseWriter, r *http.Request) {
		all, err := e.Invites()
		if err != nil {
			refuse(w, 500, err.Error())
			return
		}
		reply(w, 200, all)
	})
	mux.HandleFunc("POST /invites", act(func(r *http.Request, in InviteAsk) (any, error) { return e.MakeInvite(machine, in) }))
	mux.HandleFunc("POST /invites/{id}/revoke", act(func(r *http.Request, _ struct{}) (any, error) { return nil, e.TakeBack(machine, r.PathValue("id")) }))
	mux.HandleFunc("POST /code", act(func(r *http.Request, _ struct{}) (any, error) {
		if err := e.closedOnly(); err != nil {
			return nil, err
		}
		return map[string]string{"code": e.FirstCode()}, nil
	}))
	mux.HandleFunc("POST /let-in", act(func(r *http.Request, in struct {
		Number, Person string
		Look, Refuse   bool
	}) (any, error) {
		cfg := e.cfg.Settings.Config()
		if _, ok := cfg.Person(in.Person); !ok && (in.Person != "" || len(cfg.People) > 0) {
			return nil, errors.New("there is nobody by that name")
		}
		if in.Look {
			return e.knocks.answer(in.Number, "", false, false)
		}
		return e.AnswerAsk(machine, in.Number, in.Person, !in.Refuse)
	}))
	mux.HandleFunc("POST /people/{name}/code", act(func(r *http.Request, _ struct{}) (any, error) {
		who := r.PathValue("name")
		if err := e.closedOnly(); err != nil {
			return nil, err
		}
		if _, ok := e.cfg.Settings.Config().Person(who); !ok {
			return nil, errors.New("there is nobody by that name")
		}
		return map[string]string{"code": e.codes.make(who)}, e.noteChange(machine, "made a code for %s to sign in on another device", who)
	}))
	mux.HandleFunc("POST /people/{name}/token", act(func(r *http.Request, _ struct{}) (any, error) {
		token, err := e.NewToken(machine, r.PathValue("name"))
		return map[string]string{"token": token}, err
	}))
	mux.HandleFunc("GET /schedules", func(w http.ResponseWriter, r *http.Request) { reply(w, 200, e.Schedules("")) })
	mux.HandleFunc("POST /schedules/{id}/run", act(func(r *http.Request, _ struct{}) (any, error) {
		for _, s := range e.Schedules("") {
			if s.ID == r.PathValue("id") {
				return map[string]string{"id": s.ID}, e.RunNow(s.Profile, s.ID)
			}
		}
		return nil, errors.New("unknown schedule")
	}))
	mux.HandleFunc("POST /schedules", act(func(r *http.Request, s struct {
		Profile  string
		Schedule core.Schedule
	}) (any, error) {
		id, err := e.SaveSchedule(s.Profile, s.Schedule)
		return map[string]string{"id": id}, err
	}))
	mux.HandleFunc("GET /costs", func(w http.ResponseWriter, r *http.Request) {
		c, err := e.store.Costs()
		if err != nil {
			refuse(w, 500, err.Error())
			return
		}
		reply(w, 200, c)
	})
	mux.HandleFunc("GET /costs/shared", func(w http.ResponseWriter, r *http.Request) {
		x, err := e.Shared(func(string) bool { return true }, "")
		if err != nil {
			refuse(w, 500, err.Error())
			return
		}
		reply(w, 200, x)
	})
	mux.HandleFunc("POST /tidy", act(func(r *http.Request, p struct{ Days int }) (any, error) {
		if p.Days < 0 {
			return nil, errors.New("days cannot be negative")
		}
		return e.Tidy(time.Now().AddDate(0, 0, -p.Days))
	}))
	mux.HandleFunc("POST /backup", act(func(r *http.Request, p struct{ To string }) (any, error) {
		if p.To != "" && !filepath.IsAbs(p.To) {
			return nil, errors.New("give the whole path of the backup")
		}
		return e.BackUp(p.To)
	}))
	mux.HandleFunc("GET /usage", func(w http.ResponseWriter, r *http.Request) { reply(w, 200, e.Used()) })
	mux.HandleFunc("GET /recovery", func(w http.ResponseWriter, r *http.Request) {
		ev, err := e.lastRecovery()
		if err != nil || ev == nil {
			refuse(w, 503, "no recovery report yet")
			return
		}
		reply(w, 200, ev)
	})
	e.bringRoutes(mux)
	e.settingsAPI(mux)
	e.handsAPI(mux)
	e.liveAPI(mux)
	return mux
}
