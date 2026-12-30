package daemon

import (
	"cmp"
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"zmora/internal/core"
	"zmora/internal/memory"
)

// Self-observability: what a task actually did, in the open. The timeline of a
// task says its route (tier, provider, model, billing, fallbacks), the tools it
// used, the approvals it waited for, what each step cost and what the result
// rests on. The platform endpoint says what this Zmora is, so an agent (or a
// person) can check before acting instead of guessing.

// RouteStep is one line of a task's timeline, for programs.
type RouteStep struct {
	TS        string  `json:"ts"`
	Kind      string  `json:"kind"` // dispatched, model, tool, approval, delegated, returned, escalated, completed, failed, blocked
	Title     string  `json:"title,omitempty"`
	Tier      string  `json:"tier,omitempty"`
	Provider  string  `json:"provider,omitempty"`
	Model     string  `json:"model,omitempty"`
	Billing   string  `json:"billing,omitempty"` // free, subscription or metered
	Fallback  string  `json:"fallback,omitempty"`
	Tool      string  `json:"tool,omitempty"`
	CallID    string  `json:"call_id,omitempty"`  // pairs tool and approval steps of one call
	Approval  string  `json:"approval,omitempty"` // asked, approved or denied, and by whom
	CostUSD   float64 `json:"cost_usd,omitempty"`
	TokensIn  int     `json:"tokens_in,omitempty"`
	TokensOut int     `json:"tokens_out,omitempty"`
	Evidence  string  `json:"evidence,omitempty"`
	Detail    string  `json:"detail,omitempty"`
}

// routeOf reads a task's events into its timeline. Model steps pair the request
// (provider, tier, billing, fallback) with the answer (model, usage, cost).
func routeOf(evs []core.Event) (out []RouteStep) {
	var pending *RouteStep
	flush := func() {
		if pending != nil {
			out = append(out, *pending)
			pending = nil
		}
	}
	for _, ev := range evs {
		get := func(p any) { json.Unmarshal(ev.Payload, p) }
		switch ev.Type {
		case core.EvTaskDispatched:
			flush()
			var p core.Dispatched
			get(&p)
			out = append(out, RouteStep{TS: ev.TS, Kind: "dispatched", Tier: p.Tier, Detail: p.Reason})
		case core.EvModelRequested:
			flush()
			var p core.ModelRequested
			get(&p)
			pending = &RouteStep{TS: ev.TS, Kind: "model", Tier: p.Tier, Provider: p.Provider,
				Model: p.Model, Billing: p.Billing}
			if p.FallbackFrom != "" {
				pending.Fallback = "from " + p.FallbackFrom + ": " + p.FallbackWhy
			}
		case core.EvModelResponded:
			var p core.ModelResponded
			get(&p)
			if pending == nil {
				pending = &RouteStep{TS: ev.TS, Kind: "model"}
			}
			pending.Model = cmp.Or(p.Model, pending.Model)
			pending.CostUSD = p.Usage.CostUSD
			pending.TokensIn, pending.TokensOut = p.Usage.TokensIn, p.Usage.TokensOut
			if p.Action.Kind == core.ActComplete {
				pending.Evidence = evidenceWords(p.Action.Evidence)
			}
			flush()
		case core.EvModelFailed:
			var p core.ModelFailed
			get(&p)
			if pending == nil {
				pending = &RouteStep{TS: ev.TS, Kind: "model"}
			}
			pending.Detail = p.Error
			pending.CostUSD = p.Usage.CostUSD
			flush()
		case core.EvToolRequested:
			flush()
			var p core.ToolRequested
			get(&p)
			out = append(out, RouteStep{TS: ev.TS, Kind: "tool", Tool: p.Tool, CallID: p.CallID, Detail: p.Class})
		case core.EvToolFinished:
			var p core.ToolFinished
			get(&p)
			if len(p.Notes) > 0 {
				out = append(out, RouteStep{TS: ev.TS, Kind: "tool", CallID: p.CallID, Detail: strings.Join(p.Notes, "; ")})
			}
		case core.EvApprovalRequested:
			var p core.Approval
			get(&p)
			out = append(out, RouteStep{TS: ev.TS, Kind: "approval", Tool: p.Tool, CallID: p.CallID, Approval: "asked (" + p.Class + ")"})
		case core.EvApprovalDecided:
			var p core.Decided
			get(&p)
			what := "approved"
			if p.Decision == core.Deny {
				what = "denied"
			}
			out = append(out, RouteStep{TS: ev.TS, Kind: "approval", CallID: p.CallID, Approval: what + " by " + p.By, Detail: p.Reason})
		case core.EvTaskDelegated:
			var p core.Delegated
			get(&p)
			var goals []string
			for _, c := range p.Children {
				goals = append(goals, c.Goal)
			}
			out = append(out, RouteStep{TS: ev.TS, Kind: "delegated", Detail: strings.Join(goals, "; ")})
		case core.EvTaskReturned:
			var p core.Returned
			get(&p)
			for _, c := range p.Results {
				out = append(out, RouteStep{TS: ev.TS, Kind: "returned", Tier: c.Tier, Title: c.Goal,
					CostUSD: c.CostUSD, Evidence: evidenceWords(c.Evidence), Detail: c.State})
			}
		case core.EvTaskEscalated:
			var p core.Escalated
			get(&p)
			out = append(out, RouteStep{TS: ev.TS, Kind: "escalated", Tier: p.To, Detail: p.From + " -> " + p.To + ": " + p.Reason})
		case core.EvTaskCompleted:
			flush()
			var p core.Completed
			get(&p)
			out = append(out, RouteStep{TS: ev.TS, Kind: "completed", Title: p.Summary, Evidence: evidenceWords(p.Evidence)})
		case core.EvTaskFailed:
			flush()
			var p core.Failed
			get(&p)
			out = append(out, RouteStep{TS: ev.TS, Kind: "failed", Detail: p.Reason})
		case core.EvTaskKilled:
			flush()
			var p core.Killed
			get(&p)
			detail := "stopped by " + p.By
			if p.Reason != "" {
				detail += ": " + p.Reason
			}
			out = append(out, RouteStep{TS: ev.TS, Kind: "killed", Detail: detail})
		case core.EvTaskBlocked, core.EvBudgetExceeded:
			flush()
			var p core.Blocked
			get(&p)
			detail := p.Detail
			if detail == "" {
				detail = p.Reason
			} else if p.Reason != "" {
				detail = p.Reason + ": " + detail
			}
			kind := "blocked"
			if ev.Type == core.EvBudgetExceeded {
				kind = "budget"
			}
			out = append(out, RouteStep{TS: ev.TS, Kind: kind, Detail: detail})
		}
	}
	flush()
	return out
}

func evidenceWords(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) == nil {
		var parts []string
		for _, k := range []string{"from", "command", "page", "file"} {
			if v, ok := m[k].(string); ok && v != "" {
				parts = append(parts, k+": "+v)
			}
		}
		if len(parts) > 0 {
			return strings.Join(parts, "; ")
		}
	}
	return core.Ends(string(raw), 400)
}

// routesLine is the distinct provider/model routes a task used, for its page.
func routesLine(evs []core.Event) string {
	var seen []string
	for _, s := range routeOf(evs) {
		if s.Kind != "model" || s.Model == "" {
			continue
		}
		r := s.Model
		if s.Provider != "" {
			r = s.Provider + "/" + r
		}
		if s.Tier != "" {
			r = s.Tier + ": " + r
		}
		if !slices.Contains(seen, r) {
			seen = append(seen, r)
		}
	}
	return strings.Join(seen, " · ")
}

func (s *web) observeRoutes(m *http.ServeMux) {
	m.HandleFunc("GET /api/v1/tasks/{id}/timeline", func(w http.ResponseWriter, r *http.Request) {
		t, err := s.theirs(r)
		if err != nil {
			refuse(w, 404, errNoTask.Error())
			return
		}
		evs, err := s.e.EventsOf(t)
		if err != nil {
			refuse(w, 500, "the steps could not be read")
			return
		}
		steps := routeOf(evs)
		// Own model steps only in model_cost_usd; what helpers cost is their
		// own timelines' sum, reported apart so nothing is counted twice.
		var cost, children float64
		for _, st := range steps {
			switch st.Kind {
			case "model":
				cost += st.CostUSD
			case "returned":
				children += st.CostUSD
			}
		}
		reply(w, 200, map[string]any{"task": apiTask(s.e.soFar(t)), "timeline": steps,
			"routes": routesLine(evs), "model_cost_usd": cost,
			"children_cost_usd": children, "total_cost_usd": cost + children})
	})
	// What this Zmora is, for any agent key: check before acting on the machine.
	m.HandleFunc("GET /api/v1/platform", func(w http.ResponseWriter, r *http.Request) {
		k := usedKey(r)
		cfg := s.e.cfg.Settings.Config()
		site := cfg.Public()
		_, mode := s.e.ModeOf(k.Person)
		type prov struct {
			Name   string   `json:"name"`
			State  string   `json:"state"`
			Detail string   `json:"detail,omitempty"`
			Models []string `json:"models,omitempty"`
		}
		var provs []prov
		for _, st := range s.e.model.Statuses() {
			p := prov{Name: st.Name, State: st.State, Detail: st.Detail}
			for _, md := range st.Models {
				p.Models = append(p.Models, md.ID)
			}
			provs = append(provs, p)
		}
		chains := map[string][]string{}
		for tier, ch := range cfg.Chains[k.Person] {
			for _, st := range ch.Steps {
				chains[tier] = append(chains[tier], st.Model)
			}
		}
		text, _ := s.e.hostStatus(r.Context(), k.Person)
		execution := "sandboxed"
		if s.e.ownerPerson(k.Person) {
			execution = "trusted unless a task asks to be sandboxed"
		}
		counts := map[string]int{}
		for _, t := range s.e.Tasks() {
			if k.Agent != nil && !k.Agent.Full && t.Profile != k.Person {
				continue
			}
			if k.Agent == nil && t.Profile != k.Person && !s.e.ownerPerson(k.Person) {
				continue
			}
			counts[t.State]++
		}
		out := map[string]any{
			"version": cmp.Or(s.e.cfg.Build.Version, "dev"), "commit": s.e.cfg.Build.Commit,
			"address": site.Address, "open": site.Open, "approvals": cmp.Or(mode, "ask"),
			"helper": HostHere(), "providers": provs, "chains": chains, "status": text,
			"execution": execution, "tasks_by_state": counts,
			"update": map[string]any{"helper_here": HostHere(),
				"check": "POST /api/v1/admin/host/update_check with full access; the answer lands in the record and on the Machines page"},
			"docs": map[string]string{"guide": "/api/v1/guide", "platform": "/api/v1/platform",
				"timeline": "/api/v1/tasks/ID/timeline", "tasks": "/api/v1/tasks"},
		}
		if k.Agent != nil {
			out["you"] = s.e.self(k)
		}
		reply(w, 200, out)
	})
	// Full access only: this machine and its updates, audited like the buttons.
	m.HandleFunc("POST /api/v1/admin/host/{action}", func(w http.ResponseWriter, r *http.Request) {
		k := usedKey(r)
		if k.Agent == nil || !k.Agent.Full {
			refuse(w, 403, "this needs full access; an owner can give it under People")
			return
		}
		action := r.PathValue("action")
		if !slices.Contains([]string{"update_check", "update_apply", "restart", "rollback"}, action) {
			refuse(w, 400, "action is update_check, update_apply, restart or rollback")
			return
		}
		if err := s.e.startHostJob(k.Person+" (agent "+k.Name+")", action); err != nil {
			refuse(w, 409, err.Error())
			return
		}
		s.e.noteChange(k.Person, "the agent %s asked this machine to %s", k.Name, hostJobDoing(action))
		reply(w, 202, map[string]any{"started": action, "watch": "/api/v1/admin/status"})
	})
	// Full access (or the memory right): what is remembered, searchable.
	m.HandleFunc("GET /api/v1/admin/memory", func(w http.ResponseWriter, r *http.Request) {
		k := usedKey(r)
		if k.Agent == nil || !k.Agent.all().Memory {
			refuse(w, 403, "this agent was not given memory; an owner can give it under People")
			return
		}
		q := strings.TrimSpace(r.URL.Query().Get("q"))
		g := memory.Grant{Profile: k.Person, ReadShared: true}
		var recs []memory.Record
		err := s.e.memory.Read(func(st *memory.State) error { recs = st.List(g); return nil })
		if err == nil && q != "" {
			var hits []memory.Hit
			if hits, err = s.e.search(r.Context(), k.Person, q, g, 100); err == nil {
				recs = recs[:0]
				for _, h := range hits {
					recs = append(recs, h.Record)
				}
			}
		}
		if err != nil {
			refuse(w, 500, err.Error())
			return
		}
		type item struct {
			ID, Kind, Text, Evidence, TS string
		}
		out := []map[string]string{}
		for _, rec := range recs {
			if rec.Superseded != "" || len(out) >= 200 {
				continue
			}
			out = append(out, map[string]string{"id": rec.ID, "kind": rec.Kind, "text": rec.Text,
				"evidence": rec.Evidence, "ts": rec.TS})
		}
		reply(w, 200, map[string]any{"memory": out})
	})
}
