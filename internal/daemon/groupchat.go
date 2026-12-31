package daemon

import (
	"cmp"
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"zmora/internal/core"
)

// The group chat is the task page's primary view of the same log the timeline
// shows: who is in the room (the person, the main actor, its helpers, the side
// model), and every timeline entry said by one of them. Nothing here invents
// events: messages map one-to-one onto uiTimeline entries (delegation and
// return entries expand to one message per helper), and each message carries
// its timeline index so a click can highlight that row. The timeline itself
// stays beside it — pinned on a wide screen, a drawer on a narrow one.

// gcWho is one participant. Icon is a pixel-character symbol suffix: the
// template renders it through the shared "i" template, so "p-orch" is #i-p-orch.
type gcWho struct {
	Key, Kind, Name, Handle, Role, Icon, State, Href string
}

type gcMsg struct {
	Ev      int // index into uiTimeline: the timeline row this message came from
	Who     gcWho
	Kind    string // person, main, helper, side, system, approval, delegate, return
	Title   string
	Text    string
	Why     string
	Meta    []string
	Notes   []string
	List    []uiLink
	TS      string
	Tone    string // run, ok, bad, needs or empty, as on the timeline
	Quiet   bool
	Mention string // "@helper-1" and the like, "" for none
	Anchor  string // "#ask" while an answer is owed above, else ""
}

type gcThread struct {
	Who      gcWho
	Goal     string
	State    string
	StateKey string
	Result   string
	Model    string
	Href     string
	Open     bool // waiting on a person: shown unfolded
}

type gcView struct {
	Roster  []gcWho
	Msgs    []gcMsg
	Threads []gcThread
}

// gcIcon picks the pixel character for an actor: a named seat first, then a
// recognisable model, then the tier it runs on.
func gcIcon(seat, provider, model, tier string) string {
	switch strings.ToLower(strings.TrimSpace(seat)) {
	case "muse":
		return "p-muse"
	case "duet":
		return "p-duet"
	}
	m := strings.ToLower(provider + "/" + model)
	switch {
	case strings.Contains(m, "heretic"), strings.Contains(m, "caldera"):
		return "p-heretic"
	case strings.Contains(m, "9b"), strings.Contains(m, "nine"):
		return "p-nine"
	}
	if seat != "" {
		return "p-agent"
	}
	switch core.NormalizeTier(tier) {
	case core.TierOrchestrator, core.TierDeep:
		return "p-orch"
	case core.TierHelpers:
		return "p-heretic" // the big local helper on the person's own machine
	case core.TierSmall:
		return "p-nine" // the small local helper
	}
	return "p-agent"
}

// gcModelName is a model id short enough to be a name in the room; the full
// provider/model stays in the role line under it.
func gcModelName(model string) string {
	if i := strings.LastIndex(model, "/"); i >= 0 {
		model = model[i+1:]
	}
	return uiLine(36, model)
}

func gcHandle(s, fallback string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			b.WriteRune(r)
		case b.Len() > 0 && !strings.HasSuffix(b.String(), "-"):
			b.WriteByte('-')
		}
	}
	if h := strings.Trim(b.String(), "-"); h != "" {
		return h
	}
	return fallback
}

func gcCap(s string, n int) string {
	s = Visible(strings.TrimSpace(s))
	if r := []rune(s); len(r) > n {
		return strings.TrimSpace(string(r[:n])) + "…"
	}
	return s
}

// gcHelper is one direct child of the task, however it is known: a row on the
// page, a delegation brief, or a result that came back.
type gcHelper struct {
	who     gcWho
	goal    string
	task    *core.Task
	result  *core.ChildResult
	refused []string
	queued  bool
	note    string
}

func uiGroupChat(p TaskPage) gcView {
	t := p.T
	entries := uiTimeline(p.Events)

	personName := cmp.Or(p.Viewer.Name, t.Profile, "You")
	person := gcWho{Key: "person", Kind: "person", Name: uiLine(40, personName),
		Handle: gcHandle(personName, "you"), Role: "person", Icon: "p-person"}

	// The main actor: an agent seat if one started this, else whoever actually
	// served the last reply, else the tier it runs on.
	provider, model := t.Serving()
	tier := cmp.Or(t.Tier, t.Spec.Tier)
	seat := ""
	if t.Spec.Agent != nil {
		seat = t.Spec.Agent.Name
	}
	main := gcWho{Key: "main", Kind: "main", Icon: gcIcon(seat, provider, model, tier),
		State: uiStateOf(t, p.Halted != nil).Word}
	switch {
	case seat != "":
		main.Name, main.Handle = uiLine(40, seat), gcHandle(seat, "agent")
		main.Role = "agent seat"
		if model != "" {
			main.Role += " · " + uiLine(60, cmp.Or(provider+"/"+model, model))
		}
	case model != "":
		main.Name = gcModelName(model)
		main.Handle = gcHandle(main.Name, "orchestrator")
		main.Role = uiTier(tier) + " · " + uiLine(60, provider+"/"+model)
	default:
		main.Name = uiTier(tier)
		main.Handle = gcHandle(core.NormalizeTier(tier), "orchestrator")
		main.Role = uiTier(tier) + " tier · not started yet"
	}
	if t.Spec.IsLead() {
		main.Role += " · leads, delegates only"
	}

	system := gcWho{Key: "system", Kind: "system", Name: "Zmora", Handle: "zmora",
		Role: "the harness itself", Icon: "p-system"}

	// The side model: the small jobs beside the task (naming it, picking
	// memories, judging the answer), if any were asked.
	side, hasSide := gcSide(p.Events, t)

	// Helpers, direct children first in the order they were made.
	var helpers []*gcHelper
	byID := map[string]*gcHelper{}
	byGoal := map[string]*gcHelper{}
	addHelper := func(id, goal string) *gcHelper {
		if id != "" {
			if h := byID[id]; h != nil {
				return h
			}
		} else if h := byGoal[goal]; h != nil {
			return h
		}
		h := &gcHelper{goal: goal}
		n := len(helpers) + 1
		h.who = gcWho{Kind: "helper", Name: "Helper " + strconv.Itoa(n),
			Handle: "helper-" + strconv.Itoa(n), Role: "helper", Icon: "p-agent"}
		if id != "" {
			h.who.Key, h.who.Href = id, "/tasks/"+id
			byID[id] = h
		} else {
			h.who.Key = h.who.Handle
		}
		if goal != "" {
			byGoal[goal] = h
		}
		helpers = append(helpers, h)
		return h
	}
	kids := slices.Clone(p.Children)
	slices.SortStableFunc(kids, func(a, b Row) int {
		return cmp.Or(cmp.Compare(a.T.CreatedAt, b.T.CreatedAt), cmp.Compare(a.T.ID, b.T.ID))
	})
	for _, r := range kids {
		if r.Depth != 0 {
			continue // grandchildren live in their own parent's room
		}
		c := r.T
		h := addHelper(c.ID, c.Spec.Goal)
		h.task, h.goal = &c, c.Spec.Goal
		gcHelperWho(h)
	}

	var extraAgents []gcWho
	agentWho := func(name string) gcWho {
		for _, a := range extraAgents {
			if a.Name == uiLine(40, name) {
				return a
			}
		}
		a := gcWho{Key: "agent-" + gcHandle(name, "agent"), Kind: "helper",
			Name: uiLine(40, name), Handle: gcHandle(name, "agent"),
			Role: "agent seat", Icon: gcIcon(name, "", "", "")}
		extraAgents = append(extraAgents, a)
		return a
	}

	usedSystem := false
	var msgs []gcMsg
	for i, e := range entries {
		base := gcMsg{Ev: i, Title: e.Title, Text: e.Text, Why: e.Why, Meta: e.Meta,
			Notes: e.Notes, List: e.List, TS: e.TS, Tone: e.Tone, Quiet: e.Quiet}
		has := func(types ...string) (core.Event, bool) {
			for _, ev := range e.Raw {
				if slices.Contains(types, ev.Type) {
					return ev, true
				}
			}
			return core.Event{}, false
		}
		switch {
		case func() bool { _, ok := has(core.EvTaskDelegated); return ok }():
			ev, _ := has(core.EvTaskDelegated)
			var d core.Delegated
			json.Unmarshal(ev.Payload, &d)
			if len(d.Children) == 0 {
				base.Who, base.Kind = main, "delegate"
				msgs = append(msgs, base)
				break
			}
			for _, c := range d.Children {
				h := addHelper(c.ID, c.Goal)
				if h.task == nil {
					h.goal = c.Goal
				}
				h.refused, h.queued, h.note = c.Refused, c.Queued, c.Note
				m := base
				m.Who, m.Kind, m.List = main, "delegate", nil
				m.Mention = "@" + h.who.Handle
				m.Title = uiLine(160, c.Goal)
				switch {
				case len(c.Refused) > 0:
					m.Text, m.Tone = "Not started: "+Visible(strings.Join(c.Refused, "; ")), "bad"
				case c.Queued:
					m.Text = "Waiting for a free place."
					if h.task != nil && h.task.Spec.External {
						m.Text = liveStatus(*h.task, liveFacts{}) + "."
					}
					if c.Note != "" {
						m.Text += " " + Visible(c.Note)
					}
				default:
					m.Text = "Split off as a smaller task."
				}
				if c.ID != "" {
					m.List = []uiLink{{Href: "/tasks/" + c.ID, Text: "Open @" + h.who.Handle + "'s task"}}
				}
				msgs = append(msgs, m)
			}
		case func() bool { _, ok := has(core.EvTaskReturned); return ok }():
			ev, _ := has(core.EvTaskReturned)
			var r core.Returned
			json.Unmarshal(ev.Payload, &r)
			if len(r.Results) == 0 {
				base.Who, base.Kind = main, "main"
				msgs = append(msgs, base)
				break
			}
			for _, res := range r.Results {
				res := res
				h := addHelper(res.ID, res.Goal)
				h.result = &res
				if h.task == nil {
					h.goal = res.Goal
					gcHelperWho(h)
				}
				m := base
				m.Who, m.Kind, m.List, m.Notes = h.who, "return", nil, nil
				m.Title = uiStateOf(core.Task{State: res.State}, false).Word + " — " + uiLine(140, res.Goal)
				m.Text = gcCap(res.Summary, 1600)
				m.Why = Visible(res.Reason)
				m.Tone = map[string]string{core.StateDone: "ok", core.StateFailed: "bad",
					core.StateKilled: "bad", core.StateBlocked: "needs", core.StateWaiting: "needs"}[res.State]
				m.Meta = nil
				if res.Model != "" {
					m.Meta = append(m.Meta, uiLine(80, cmp.Or(res.Provider+"/"+res.Model, res.Model)))
				} else if res.Tier != "" {
					m.Meta = append(m.Meta, uiTier(res.Tier)+" tier")
				}
				if res.CostUSD > 0 {
					m.Meta = append(m.Meta, uiUSD(res.CostUSD)+" list price")
				}
				if res.ID != "" {
					m.List = []uiLink{{Href: "/tasks/" + res.ID, Text: "Open this helper's task"}}
				}
				msgs = append(msgs, m)
			}
		case func() bool { _, ok := has(core.EvTaskCreated); return ok }():
			ev, _ := has(core.EvTaskCreated)
			var sp core.Spec
			json.Unmarshal(ev.Payload, &sp)
			base.Who, base.Kind = person, "person"
			base.Mention = "@" + main.Handle
			if said := core.Said(sp); said != "" {
				base.Title, base.Text = "", gcCap(said, 1600)
			} else if sp.Goal != "" {
				base.Title, base.Text = uiLine(200, sp.Goal), ""
			}
			msgs = append(msgs, base)
		case gcAsideTitle(e.Title):
			base.Who, base.Kind = side, "side"
			msgs = append(msgs, base)
		case func() bool {
			_, asked := has(core.EvApprovalRequested)
			_, settled := has(core.EvApprovalDecided, core.EvToolStarted, core.EvToolFinished, core.EvToolLost)
			return asked && !settled
		}():
			base.Who, base.Kind = main, "approval"
			base.Mention = "@" + person.Handle
			if t.State == core.StateWaiting {
				base.Anchor = "#ask"
			}
			msgs = append(msgs, base)
		case func() bool {
			ev, ok := has(core.EvApprovalDecided)
			if !ok {
				return false
			}
			var d core.Decided
			json.Unmarshal(ev.Payload, &d)
			return d.Decision == core.Deny
		}():
			base.Who, base.Kind = person, "approval"
			msgs = append(msgs, base)
		case func() bool { _, ok := has(core.EvTaskResolved); return ok }():
			ev, _ := has(core.EvTaskResolved)
			var r core.Resolved
			json.Unmarshal(ev.Payload, &r)
			if r.Agent != "" {
				base.Who, base.Kind = agentWho(r.Agent), "helper"
			} else {
				base.Who, base.Kind = person, "person"
			}
			msgs = append(msgs, base)
		case func() bool {
			_, ok := has(core.EvTaskMarked, core.EvTaskAdjusted, core.EvBrowserTaken, core.EvBrowserGiven)
			return ok
		}():
			base.Who, base.Kind = person, "person"
			msgs = append(msgs, base)
		case func() bool { _, ok := has(core.EvTaskKilled); return ok }():
			ev, _ := has(core.EvTaskKilled)
			var k core.Killed
			json.Unmarshal(ev.Payload, &k)
			if k.Reason == core.Outran || k.By == "" {
				base.Who, base.Kind, usedSystem = system, "system", true
			} else {
				base.Who, base.Kind = person, "person"
			}
			msgs = append(msgs, base)
		case func() bool {
			_, ok := has(core.EvTaskHeld, core.EvTaskUnheld, core.EvTaskCompacted, core.EvTaskDispatched, core.EvTaskEscalated)
			return ok
		}():
			base.Who, base.Kind, usedSystem = system, "system", true
			if _, ok := has(core.EvTaskEscalated); ok {
				base.Mention = "@" + main.Handle
			}
			msgs = append(msgs, base)
		case func() bool { _, ok := has(core.EvTaskBlocked, core.EvBudgetExceeded); return ok }():
			base.Who, base.Kind = main, "approval"
			base.Mention = "@" + person.Handle
			if t.State == core.StateBlocked {
				base.Anchor = "#ask"
			}
			msgs = append(msgs, base)
		case func() bool { _, ok := has(core.EvTaskClaimed, core.EvTaskProgress, core.EvTaskReleased); return ok }():
			name := t.Spec.ToAgent
			if ev, ok := has(core.EvTaskProgress); ok {
				var pr core.Progress
				json.Unmarshal(ev.Payload, &pr)
				name = pr.Name
			}
			base.Who, base.Kind = agentWho(name), "helper"
			msgs = append(msgs, base)
		case func() bool { _, ok := has(core.EvTaskCompleted); return ok }():
			base.Who, base.Kind = main, "main"
			if t.Result != nil && t.Result.Summary != "" {
				base.Text = gcCap(t.Result.Summary, 2000)
				if len(base.List) > 0 {
					base.Notes = append(base.Notes, "Files it left are listed below and in the result.")
				}
			}
			msgs = append(msgs, base)
		default:
			base.Who, base.Kind = main, "main"
			msgs = append(msgs, base)
		}
	}

	roster := []gcWho{person, main}
	for _, h := range helpers {
		roster = append(roster, h.who)
	}
	roster = append(roster, extraAgents...)
	if hasSide {
		roster = append(roster, side)
	}
	if usedSystem {
		roster = append(roster, system)
	}

	var threads []gcThread
	for _, h := range helpers {
		threads = append(threads, gcThreadOf(h, p.Halted != nil))
	}
	return gcView{Roster: roster, Msgs: msgs, Threads: threads}
}

// gcHelperWho names a helper by its seat or the model that served it, keeping
// its stable @helper-N handle for mentions either way.
func gcHelperWho(h *gcHelper) {
	seat, provider, model, tier := "", "", "", ""
	if h.task != nil {
		provider, model = h.task.Serving()
		tier = cmp.Or(h.task.Tier, h.task.Spec.Tier)
		if h.task.Spec.Agent != nil {
			seat = h.task.Spec.Agent.Name
		}
		seat = cmp.Or(seat, h.task.Spec.ToAgent)
		h.who.State = uiStateOf(*h.task, false).Word
	}
	if h.result != nil {
		provider, model = cmp.Or(provider, h.result.Provider), cmp.Or(model, h.result.Model)
		tier = cmp.Or(tier, h.result.Tier)
		h.who.State = uiStateOf(core.Task{State: h.result.State}, false).Word
	}
	h.who.Icon = gcIcon(seat, provider, model, tier)
	switch {
	case seat != "":
		h.who.Name, h.who.Role = uiLine(40, seat), "agent seat · helper"
	case model != "":
		h.who.Name = gcModelName(model)
		h.who.Role = "helper · " + uiLine(60, provider+"/"+model)
	case tier != "":
		h.who.Role = "helper · " + uiTier(tier) + " tier"
	}
}

func gcThreadOf(h *gcHelper, halted bool) gcThread {
	th := gcThread{Who: h.who, Goal: Visible(h.goal), Href: h.who.Href}
	switch {
	case h.task != nil:
		st := uiStateOf(*h.task, halted)
		th.State, th.StateKey = st.Word, st.Key
		th.Open = h.task.State == core.StateWaiting || h.task.State == core.StateBlocked
		if provider, model := h.task.Serving(); model != "" {
			th.Model = uiLine(80, provider+"/"+model)
		} else if tier := cmp.Or(h.task.Tier, h.task.Spec.Tier); tier != "" {
			th.Model = uiTier(tier) + " tier"
		}
		switch {
		case h.task.Result != nil && h.task.Result.Summary != "":
			th.Result = gcCap(h.task.Result.Summary, 1600)
		case h.task.Detail != "":
			th.Result = gcCap(h.task.Detail, 1600)
		case h.task.Reason != "":
			th.Result = Visible(uiUpper(h.task.Reason))
		}
	case h.result != nil:
		st := uiStateOf(core.Task{State: h.result.State}, false)
		th.State, th.StateKey = st.Word, st.Key
		th.Result = gcCap(cmp.Or(h.result.Summary, h.result.Reason), 1600)
		if h.result.Model != "" {
			th.Model = uiLine(80, cmp.Or(h.result.Provider+"/"+h.result.Model, h.result.Model))
		}
	case len(h.refused) > 0:
		th.State, th.StateKey = "Not started", "failed"
		th.Result = Visible(strings.Join(h.refused, "; "))
	case h.queued:
		th.State, th.StateKey = "Queued", "queued"
		th.Result = Visible(cmp.Or(h.note, "Waiting for a free place."))
	default:
		th.State, th.StateKey = "Split off", "queued"
	}
	if th.Result == "" {
		th.Result = map[string]string{"running": "Still working.", "queued": "Waiting for a free place.",
			"needs": "Waiting for a person."}[th.StateKey]
	}
	return th
}

// gcSide is the side-model participant, if the log shows it was asked anything.
func gcSide(evs []core.Event, t core.Task) (gcWho, bool) {
	model := ""
	var jobs []string
	for _, ev := range evs {
		if ev.Type != core.EvAsideAnswered {
			continue
		}
		var a core.AsideAnswered
		json.Unmarshal(ev.Payload, &a)
		if a.Model != "" {
			model = a.Model
		}
		job := map[string]string{core.AsideTitle: "names tasks", core.AsideRecall: "picks memories",
			core.AsideSize: "sorts tasks"}[a.Key]
		switch {
		case strings.HasPrefix(a.Key, "judge/"):
			job = "judges answers"
		case strings.HasPrefix(a.Key, "history/"):
			job = "sums up long tasks"
		}
		if job != "" && !slices.Contains(jobs, job) {
			jobs = append(jobs, job)
		}
	}
	if model == "" && len(jobs) == 0 && len(t.Asides) == 0 {
		return gcWho{}, false
	}
	who := gcWho{Key: "side", Kind: "side", Name: "Side model", Handle: "side", Icon: "p-side"}
	if model != "" {
		who.Name = gcModelName(model)
	}
	who.Role = "side model"
	if len(jobs) > 0 {
		who.Role += " · " + strings.Join(jobs, ", ")
	}
	return who, true
}

// gcAsideTitle: the timeline titles a side model's visible work gets (see
// uiAside). An aside folded into another entry keeps that entry's speaker.
func gcAsideTitle(title string) bool {
	for _, pre := range []string{"Named it ", "Looked at what earlier work left behind",
		"Summed up its earlier steps", "Another model checked the answer",
		"Nobody could check the answer"} {
		if strings.HasPrefix(title, pre) {
			return true
		}
	}
	return false
}
