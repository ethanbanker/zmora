package daemon

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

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
	TS       string `json:"ts"`
	Kind     string `json:"kind"` // dispatched, model, aside, tool, approval, delegated, returned, escalated, completed, failed, blocked
	Title    string `json:"title,omitempty"`
	Tier     string `json:"tier,omitempty"`
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model,omitempty"`
	// ModelDisplay is Model as people read it: a display_name from
	// the chain step, or a known-model label ("qwen4-caldera
	// (heretic)"). Model stays the routing id.
	ModelDisplay string `json:"model_display,omitempty"`
	Billing      string `json:"billing,omitempty"` // free, subscription or metered
	Fallback     string `json:"fallback,omitempty"`
	Tool         string `json:"tool,omitempty"`
	// Input is the exact command of a shell, network_shell or root call:
	// ordinary shell runs card-free (docs/SHELL-CARDS.md), so the
	// timeline carries what ran, not only that something did.
	Input    string  `json:"input,omitempty"`
	CallID   string  `json:"call_id,omitempty"`  // pairs tool and approval steps of one call
	Approval string  `json:"approval,omitempty"` // asked, approved or denied, and by whom
	CostUSD  float64 `json:"cost_usd,omitempty"` // list price, whatever the billing
	// MeteredUSD is money actually spent on this step: CostUSD when the
	// billing is metered, else absent (free and subscription steps spend
	// nothing as they run; the dollar budget counts only this).
	MeteredUSD float64 `json:"metered_usd,omitempty"`
	TokensIn   int     `json:"tokens_in,omitempty"`
	TokensOut  int     `json:"tokens_out,omitempty"`
	// UsageEstimated: the provider reported no usage for this step, so
	// the tokens are counted from what was sent and a metered cost is
	// the amount set aside — unknown, not zero and not measured.
	UsageEstimated bool   `json:"usage_estimated,omitempty"`
	Evidence       string `json:"evidence,omitempty"`
	Detail         string `json:"detail,omitempty"`
}

// noCostWords explains a model step with no cost, so it does not read as
// missing data: free work costs nothing, a subscription step with no
// list-price cost reported spent nothing metered, and a metered step with
// no cost is a provider that reported none.
func noCostWords(billing string, cost float64, estimated bool) string {
	if cost > 0 {
		return ""
	}
	switch billing {
	case core.BillingFree:
		return "no cost: a free (local) route"
	case core.BillingSubscription:
		return "no metered cost: a subscription route, and no list-price cost was reported for this step"
	case core.BillingMetered:
		if estimated {
			return "no cost reported by the provider; usage is estimated, so the cost is unknown, not zero"
		}
		return "no cost reported by the provider for this metered step"
	default:
		return "no cost recorded for this step"
	}
}

// routeOf reads a task's events into its timeline. Model steps pair the request
// (provider, tier, billing, fallback) with the answer (model, usage, cost).
func routeOf(evs []core.Event) (out []RouteStep) {
	var pending *RouteStep
	asides := map[string]RouteStep{} // side questions asked, by key, until answered
	flush := func() {
		if pending != nil {
			out = append(out, *pending)
			pending = nil
		}
	}
	for _, ev := range evs {
		get := func(p any) { json.Unmarshal(ev.Payload, p) }
		switch ev.Type {
		case core.EvTaskCreated, core.EvTaskCompacted:
			// Which skills it was given, and whether the harness attached
			// them itself by matching the goal: reuse is measurable here.
			var sp core.Spec
			if ev.Type == core.EvTaskCreated {
				get(&sp)
			} else {
				var p core.Compacted
				get(&p)
				sp = p.Task.Spec
			}
			if sp.Locked() {
				out = append(out, RouteStep{TS: ev.TS, Kind: "locked", Provider: sp.LockedProvider, Model: sp.LockedModel,
					Detail: "this chat is locked to " + sp.LockedProvider + "/" + sp.LockedModel + "; no other provider or model runs here (/model auto unlocks)"})
			} else if sp.LocalOnly {
				out = append(out, RouteStep{TS: ev.TS, Kind: "locked", Detail: "this chat is local only (/local); only free models run here"})
			}
			if len(sp.SkillPins) > 0 {
				var names []string
				for _, pin := range sp.SkillPins {
					names = append(names, pin.Name+"@"+pin.Version)
				}
				detail := "given skills " + strings.Join(names, ", ")
				if len(sp.AutoSkills) > 0 {
					detail += " (attached by matching the goal: " + strings.Join(sp.AutoSkills, "; ") + ")"
				}
				out = append(out, RouteStep{TS: ev.TS, Kind: "skills", Detail: detail})
			} else if len(sp.AutoNearMiss) > 0 {
				out = append(out, RouteStep{TS: ev.TS, Kind: "skills",
					Detail: "no skill attached; nearest match under the threshold: " + strings.Join(sp.AutoNearMiss, "; ")})
			}
		case core.EvTaskDispatched:
			flush()
			var p core.Dispatched
			get(&p)
			out = append(out, RouteStep{TS: ev.TS, Kind: "dispatched", Tier: core.NormalizeTier(p.Tier), Detail: p.Reason})
		case core.EvModelRequested:
			flush()
			var p core.ModelRequested
			get(&p)
			pending = &RouteStep{TS: ev.TS, Kind: "model", Tier: core.NormalizeTier(p.Tier), Provider: p.Provider,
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
			if pending.Billing == core.BillingMetered {
				pending.MeteredUSD = p.Usage.CostUSD
			}
			pending.TokensIn, pending.TokensOut = p.Usage.TokensIn, p.Usage.TokensOut
			pending.UsageEstimated = p.Usage.Estimated
			if why := noCostWords(pending.Billing, pending.CostUSD, pending.UsageEstimated); why != "" {
				pending.Detail = why
			}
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
			if why := noCostWords(pending.Billing, pending.CostUSD, p.Usage.Estimated); why != "" && pending.Detail != "" {
				pending.Detail += " (" + why + ")"
			}
			if pending.Billing == core.BillingMetered {
				pending.MeteredUSD = p.Usage.CostUSD
			}
			pending.TokensIn, pending.TokensOut = p.Usage.TokensIn, p.Usage.TokensOut
			pending.UsageEstimated = p.Usage.Estimated
			flush()
		case core.EvToolRequested:
			flush()
			var p core.ToolRequested
			get(&p)
			detail := p.Class
			if p.Index > 0 {
				detail += ", call " + strconv.Itoa(p.Index+1) + " of a batch"
			}
			step := RouteStep{TS: ev.TS, Kind: "tool", Tool: p.Tool, CallID: p.CallID, Detail: detail}
			if p.Tool == "shell" || p.Tool == "network_shell" || p.Tool == core.RootCommand {
				step.Input = short(uiInput(p.Input), 2000)
			}
			out = append(out, step)
		case core.EvToolFinished:
			var p core.ToolFinished
			get(&p)
			if len(p.Notes) > 0 {
				out = append(out, RouteStep{TS: ev.TS, Kind: "tool", CallID: p.CallID, Detail: strings.Join(p.Notes, "; ")})
			}
			if p.WaitedMS >= 1000 {
				out = append(out, RouteStep{TS: ev.TS, Kind: "waiting", CallID: p.CallID,
					Detail: "waited " + ago(time.Duration(p.WaitedMS)*time.Millisecond) + " on a card for its person"})
			}
		case core.EvApprovalRequested:
			var p core.Approval
			get(&p)
			detail := p.Why
			if detail == "" {
				detail = "asked because of its class (" + p.Class + ")"
			}
			out = append(out, RouteStep{TS: ev.TS, Kind: "approval", Tool: p.Tool, CallID: p.CallID, Approval: "asked (" + p.Class + ")", Detail: detail})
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
				goal := c.Goal
				switch {
				case len(c.Refused) > 0:
					goal += " [refused: " + strings.Join(c.Refused, "; ") + "]"
				case c.Queued:
					goal += " [queued: " + cmp.Or(c.Note, "admitted, starts as a slot frees") + "]"
				case c.Board:
					goal += " [board]"
				}
				goals = append(goals, goal)
			}
			out = append(out, RouteStep{TS: ev.TS, Kind: "delegated", Detail: strings.Join(goals, "; ")})
		case core.EvGateRefused:
			// A refused delegate/tool answer belongs in the timeline, not
			// only in the prose the model was told: otherwise a delegation
			// that never happened is invisible here.
			flush()
			var p core.GateRefused
			get(&p)
			out = append(out, RouteStep{TS: ev.TS, Kind: "refused", Detail: strings.Join(p.Reasons, "; ")})
		case core.EvTaskReturned:
			var p core.Returned
			get(&p)
			for _, c := range p.Results {
				out = append(out, RouteStep{TS: ev.TS, Kind: "returned", Tier: core.NormalizeTier(c.Tier), Title: c.Goal, Provider: c.Provider, Model: c.Model, ModelDisplay: c.ModelDisplay,					CostUSD: c.CostUSD, MeteredUSD: c.MeteredUSD, UsageEstimated: c.UsageEstimated, Evidence: evidenceWords(c.Evidence), Detail: c.State})
			}
		case core.EvTaskHeld:
			var p core.Held
			get(&p)
			out = append(out, RouteStep{TS: ev.TS, Kind: "waiting", Detail: p.Why})
		case core.EvTaskUnheld:
			var p core.Unheld
			get(&p)
			out = append(out, RouteStep{TS: ev.TS, Kind: "waiting", Detail: fmt.Sprintf("went on after waiting %.1fs", float64(p.WaitedMS)/1000)})
		case core.EvTaskEscalated:
			var p core.Escalated
			get(&p)
			kind := "escalated"
			p.From, p.To = core.NormalizeTier(p.From), core.NormalizeTier(p.To) // recorded before the rename, maybe
			if p.To == core.TierHelpers && p.From != core.TierHelpers {
				kind = "fell_through" // a budget move down, not a stronger model
			}
			out = append(out, RouteStep{TS: ev.TS, Kind: kind, Tier: p.To, Detail: p.From + " -> " + p.To + ": " + p.Reason})
		case core.EvAsideRequested:
			// The harness's own small work around a task (its title, how big
			// it is, a summary of its earlier steps) is a model call like
			// any other: the timeline says which model did it and what it
			// cost, or routing questions cannot be answered from the record.
			var p core.AsideRequested
			get(&p)
			asides[p.Key] = RouteStep{TS: ev.TS, Kind: "aside", Tier: core.NormalizeTier(p.Tier), Provider: p.Provider,
				Model: p.Model, Billing: p.Billing}
		case core.EvAsideAnswered:
			var p core.AsideAnswered
			get(&p)
			step, ok := asides[p.Key]
			if !ok {
				step = RouteStep{TS: ev.TS, Kind: "aside", Tier: p.Role}
			}
			delete(asides, p.Key)
			step.Model = cmp.Or(p.Model, step.Model)
			step.CostUSD = p.Usage.CostUSD
			if step.Billing == core.BillingMetered {
				step.MeteredUSD = p.Usage.CostUSD
			}
			step.TokensIn, step.TokensOut = p.Usage.TokensIn, p.Usage.TokensOut
			step.UsageEstimated = p.Usage.Estimated
			switch {
			case p.Error != "":
				step.Detail = p.Error
			case p.Key == core.AsideTitle:
				step.Title = p.Used
			case p.Used != "":
				step.Detail = short(p.Used, 200)
			}
			if why := noCostWords(step.Billing, step.CostUSD, step.UsageEstimated); why != "" && step.Detail == "" {
				step.Detail = why
			}
			out = append(out, step)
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
	for i := range out {
		if out[i].Model != "" && out[i].ModelDisplay == "" {
			out[i].ModelDisplay = core.ModelDisplayName(out[i].Model)
		}
	}
	return out
}

// displaySteps re-reads each step's model display name from the
// config, so a display_name on a chain step shows on timelines too,
// not only the known-model label routeOf can see from the record.
func (e *Engine) displaySteps(steps []RouteStep) []RouteStep {
	for i := range steps {
		if steps[i].Model != "" {
			steps[i].ModelDisplay = e.modelDisplay(steps[i].Provider, steps[i].Model)
		}
	}
	return steps
}

// modelDisplay is provider/model as people read it, config display
// name first; a bare engine with no settings still gets the
// known-model label.
func (e *Engine) modelDisplay(provider, model string) string {
	if e.cfg.Settings != nil {
		return e.cfg.Settings.Config().ModelDisplay(provider, model)
	}
	return core.ModelDisplayName(model)
}

// routesLineOf is routesLine with the config's display names.
func (e *Engine) routesLineOf(evs []core.Event) string {
	return routesOfSteps(e.displaySteps(routeOf(evs)))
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
// The model is named as people read it (ModelDisplay: "qwen4-caldera
// (heretic)"), the provider by its id.
func routesLine(evs []core.Event) string {
	return routesOfSteps(routeOf(evs))
}

func routesOfSteps(steps []RouteStep) string {
	var seen []string
	for _, s := range steps {
		if s.Kind != "model" && s.Kind != "aside" || s.Model == "" {
			continue
		}
		r := cmp.Or(s.ModelDisplay, s.Model)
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
		out, err := s.e.timelineOf(t)
		if err != nil {
			refuse(w, 500, "the steps could not be read")
			return
		}
		reply(w, 200, out)
	})
	// What this Zmora is, for any agent key: check before acting on the machine.
	// An owner's full-access seat also gets the observability picture in it,
	// and that look goes in the record.
	m.HandleFunc("GET /api/v1/platform", func(w http.ResponseWriter, r *http.Request) {
		k := usedKey(r)
		if s.e.fullSeat(k) {
			_ = s.e.auditObservability(k)
		}
		reply(w, 200, s.e.platformState(r.Context(), k.Person, &k))
	})
	s.observabilityRoute(m)
	// Full access only: this machine and its updates, audited like the buttons.
	m.HandleFunc("POST /api/v1/admin/host/{action}", func(w http.ResponseWriter, r *http.Request) {
		k := usedKey(r)
		if !s.e.fullSeat(k) {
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
	// ?q= searches, ?limit= caps the answer (200 at most), and a full seat
	// may look at another person's with ?profile=.
	m.HandleFunc("GET /api/v1/admin/memory", func(w http.ResponseWriter, r *http.Request) {
		k := usedKey(r)
		if k.Agent == nil || !k.Agent.all().Memory {
			refuse(w, 403, "this agent was not given memory; an owner can give it under People")
			return
		}
		profile := k.Person
		if p := r.URL.Query().Get("profile"); p != "" && p != k.Person {
			if !s.e.fullSeat(k) {
				refuse(w, 403, errFullOnly.Error())
				return
			}
			profile = p
		}
		limit := 200
		if n, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && n > 0 {
			limit = min(n, 200)
		}
		q := strings.TrimSpace(r.URL.Query().Get("q"))
		g := memory.Grant{Profile: profile, ReadShared: true}
		var recs []memory.Record
		var err error
		if r.URL.Query().Get("retracted") == "1" {
			// What was taken out, for restore. Full access only: these are
			// the records somebody decided should not answer any more.
			if !s.e.fullSeat(k) {
				refuse(w, 403, errFullOnly.Error())
				return
			}
			err = s.e.memory.Read(func(st *memory.State) error { recs = st.Retracted(g); return nil })
		} else if q != "" {
			var hits []memory.Hit
			if hits, err = s.e.search(r.Context(), profile, q, g, limit); err == nil {
				for _, h := range hits {
					recs = append(recs, h.Record)
				}
			}
		} else {
			err = s.e.memory.Read(func(st *memory.State) error { recs = st.List(g); return nil })
		}
		if err != nil {
			refuse(w, 500, err.Error())
			return
		}
		out := []map[string]any{}
		for _, rec := range recs {
			if (rec.Superseded != "" && !rec.Suppressed()) || len(out) >= limit {
				continue
			}
			item := map[string]any{"id": rec.ID, "kind": rec.Kind, "text": rec.Text,
				"evidence": rec.Evidence, "ts": rec.TS, "task": rec.Task}
			if rec.Subject != "" {
				item["subject"], item["value"] = rec.Subject, rec.Value
			}
			if rec.Status != "" {
				item["status"] = rec.Status
			}
			if len(rec.Conflicts) > 0 {
				item["disputed_by"] = rec.Conflicts
			}
			if rec.Suppressed() {
				item["retracted"] = true
				if rec.RetractedBy != "" {
					item["retracted_by"], item["retracted_reason"], item["retracted_at"] =
						rec.RetractedBy, rec.RetractedReason, rec.RetractedAt
				}
				if len(rec.RetractedVia) > 0 {
					item["retracted_via"] = rec.RetractedVia
				}
			}
			out = append(out, item)
		}
		reply(w, 200, map[string]any{"memory": out})
	})
	// Full access only: take a record out of memory, audited with the reason.
	m.HandleFunc("POST /api/v1/admin/memory/{id}/retract", func(w http.ResponseWriter, r *http.Request) {
		b, ok := body(w, r)
		if !ok {
			return
		}
		var in struct {
			Profile string `json:"profile"`
			Reason  string `json:"reason"`
		}
		if len(b) > 0 && json.Unmarshal(b, &in) != nil {
			refuse(w, 400, `the body is JSON like {"reason": "wrong port", "profile": "ada"}`)
			return
		}
		err := s.e.retractBySeat(usedKey(r), r.PathValue("id"), in.Profile, in.Reason)
		switch {
		case errors.Is(err, errFullOnly):
			refuse(w, 403, err.Error())
		case err != nil:
			refuse(w, 409, err.Error())
		default:
			reply(w, 200, map[string]any{"id": r.PathValue("id"), "retracted": true})
		}
	})
	// Full access only: undo a retraction, audited with the reason. Evidence
	// suppressed only through the record comes back with it.
	m.HandleFunc("POST /api/v1/admin/memory/{id}/restore", func(w http.ResponseWriter, r *http.Request) {
		b, ok := body(w, r)
		if !ok {
			return
		}
		var in struct {
			Profile string `json:"profile"`
			Reason  string `json:"reason"`
		}
		if len(b) > 0 && json.Unmarshal(b, &in) != nil {
			refuse(w, 400, `the body is JSON like {"reason": "it was right", "profile": "ada"}`)
			return
		}
		err := s.e.restoreBySeat(usedKey(r), r.PathValue("id"), in.Profile, in.Reason)
		switch {
		case errors.Is(err, errFullOnly):
			refuse(w, 403, err.Error())
		case err != nil:
			refuse(w, 409, err.Error())
		default:
			reply(w, 200, map[string]any{"id": r.PathValue("id"), "restored": true})
		}
	})
	// Full access only: bulk retract under a confirmed scope. Exactly one of
	// query or ids, plus expected_count confirmed against what the scope
	// matches now; a mismatch retracts nothing and says the real count.
	m.HandleFunc("POST /api/v1/admin/memory/bulk-retract", func(w http.ResponseWriter, r *http.Request) {
		b, ok := body(w, r)
		if !ok {
			return
		}
		var in struct {
			Profile       string   `json:"profile"`
			Reason        string   `json:"reason"`
			Query         string   `json:"query"`
			IDs           []string `json:"ids"`
			ExpectedCount int      `json:"expected_count"`
		}
		if len(b) == 0 || json.Unmarshal(b, &in) != nil {
			refuse(w, 400, `the body is JSON like {"query": "qa", "expected_count": 12, "reason": "qa cleanup"}`)
			return
		}
		ids, suppressed, err := s.e.retractBulkBySeat(usedKey(r),
			memory.BulkScope{Query: strings.TrimSpace(in.Query), IDs: in.IDs},
			in.ExpectedCount, in.Profile, in.Reason)
		switch {
		case errors.Is(err, errFullOnly):
			refuse(w, 403, err.Error())
		case err != nil:
			refuse(w, 409, err.Error())
		default:
			reply(w, 200, map[string]any{"retracted": ids, "count": len(ids), "suppressed": suppressed})
		}
	})
}
