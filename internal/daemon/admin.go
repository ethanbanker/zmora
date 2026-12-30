package daemon

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"

	"zmora/internal/core"
	"zmora/internal/model"
)

// An owner may give an agent seat admin rights, one at a time: Logs (read the
// record of what happened) and Settings (read and change settings as its
// person). Only an owner can grant them, they are off unless chosen, and taking
// them away in the People page ends them on the next request, because the key
// is looked up every time. Approving, denying and answering for a person are
// still not here, for any key.

// adminKey is the agent key of a request, if it has the right asked for.
func (s *web) adminKey(w http.ResponseWriter, r *http.Request, logs, settings bool) (APIKey, model.Person, bool) {
	k := usedKey(r)
	if k.Agent == nil || logs && !k.Agent.all().Logs || settings && !k.Agent.all().Settings {
		refuse(w, 403, "this agent was not given that right; an owner can give it under People")
		return k, model.Person{}, false
	}
	me, ok := s.e.cfg.Settings.Config().Person(k.Person)
	if !ok {
		refuse(w, 403, "there is no such person any more")
		return k, me, false
	}
	return k, me, true
}

func (s *web) adminRoutes(m *http.ServeMux) {
	m.HandleFunc("GET /api/v1/admin/status", func(w http.ResponseWriter, r *http.Request) {
		k := usedKey(r)
		if k.Agent == nil || !k.Agent.all().Logs && !k.Agent.all().Settings {
			refuse(w, 403, "this agent was not given that right; an owner can give it under People")
			return
		}
		text, err := s.e.hostStatus(r.Context(), k.Person)
		if err != nil {
			refuse(w, 500, err.Error())
			return
		}
		reply(w, 200, map[string]string{"status": text})
	})
	m.HandleFunc("GET /api/v1/admin/events", func(w http.ResponseWriter, r *http.Request) {
		k, me, ok := s.adminKey(w, r, true, false)
		if !ok {
			return
		}
		var after int64
		if v := r.URL.Query().Get("after"); v != "" {
			if after, ok = parseAfter(v); !ok {
				refuse(w, 400, "after is the number of an event, such as 0")
				return
			}
		}
		limit := eventsMost
		if v := r.URL.Query().Get("limit"); v != "" {
			if n, err := strconv.Atoi(v); err == nil && n > 0 && n < limit {
				limit = n
			}
		}
		profile := k.Person
		if me.Owner {
			profile = "" // an owner's agent, given Logs by the owner, sees the whole record
		}
		evs, err := s.e.store.EventsOfProfile(profile, after, limit+1)
		if err != nil {
			refuse(w, 500, "the record could not be read")
			return
		}
		out := struct {
			Events []core.Event `json:"events"`
			More   bool         `json:"more"`
		}{Events: []core.Event{}}
		for _, ev := range evs {
			if len(out.Events) == limit {
				out.More = true
				break
			}
			out.Events = append(out.Events, ev)
		}
		reply(w, 200, out)
	})
	m.HandleFunc("GET /api/v1/admin/settings", func(w http.ResponseWriter, r *http.Request) {
		_, me, ok := s.adminKey(w, r, false, true)
		if !ok {
			return
		}
		v, err := s.e.settingsOf(me)
		if err != nil {
			refuse(w, 500, err.Error())
			return
		}
		reply(w, 200, v)
	})
	change := func(do func(r *http.Request, me model.Person, f url.Values) (any, error)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			k, me, ok := s.adminKey(w, r, false, true)
			if !ok {
				return
			}
			b, ok := body(w, r)
			if !ok {
				return
			}
			var in struct {
				Form url.Values `json:"form"`
			}
			if len(b) > 0 {
				if err := json.Unmarshal(b, &in); err != nil {
					refuse(w, 400, "the change is JSON like {\"form\": {\"daily_usd\": [\"5\"]}}")
					return
				}
			}
			if in.Form == nil {
				in.Form = url.Values{}
			}
			out, err := do(r, me, in.Form)
			if err != nil {
				refuse(w, 409, err.Error())
				return
			}
			s.e.noteChange(k.Person, "the agent %s changed settings", k.Name)
			reply(w, 200, out)
		}
	}
	m.HandleFunc("POST /api/v1/admin/settings/providers", change(func(r *http.Request, me model.Person, f url.Values) (any, error) {
		p, problems, err := s.e.saveProvider(me, model.Provider{Kind: f.Get("kind"), Owner: me.Name}, f)
		if err == nil && len(problems) > 0 {
			err = problemsError(problems)
		}
		if err != nil {
			return nil, err
		}
		return ProviderAdded{ID: p.ID, Test: s.e.testProvider(r.Context(), p.ID)}, nil
	}))
	// Editing in place, as the browser's provider page does: the same form,
	// fields left out keep their values, and the id (and every chain naming
	// it) survives. That is how a billing label is flipped without removing
	// and re-adding the provider.
	m.HandleFunc("POST /api/v1/admin/settings/providers/{id}", change(func(r *http.Request, me model.Person, f url.Values) (any, error) {
		p, err := s.e.editProvider(me, r.PathValue("id"), f)
		if err != nil {
			return nil, err
		}
		return map[string]any{"done": true, "id": p.ID, "name": p.Name, "billing": p.Bills()}, nil
	}))
	m.HandleFunc("POST /api/v1/admin/settings/providers/{id}/remove", change(func(r *http.Request, me model.Person, _ url.Values) (any, error) {
		return map[string]bool{"done": true}, s.e.removeProvider(me, r.PathValue("id"))
	}))
	m.HandleFunc("POST /api/v1/admin/settings/chains/{tier}", change(func(r *http.Request, me model.Person, f url.Values) (any, error) {
		_, err := s.e.saveChain(me, r.PathValue("tier"), f)
		return map[string]bool{"done": err == nil}, err
	}))
	m.HandleFunc("POST /api/v1/admin/settings/budget", change(func(r *http.Request, me model.Person, f url.Values) (any, error) {
		err := s.e.setBudget(me, f.Get("daily_usd"))
		return map[string]bool{"done": err == nil}, err
	}))
	m.HandleFunc("POST /api/v1/admin/settings/rules", change(func(r *http.Request, me model.Person, f url.Values) (any, error) {
		_, err := s.e.saveRules(r.Context(), me, f)
		return map[string]bool{"done": err == nil}, err
	}))
	s.scheduleAdminRoutes(m)
}

func parseAfter(v string) (int64, bool) {
	n, err := strconv.ParseInt(v, 10, 64)
	return n, err == nil && n >= 0
}
