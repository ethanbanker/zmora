package daemon

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"zmora/internal/core"
	"zmora/internal/cron"
	"zmora/internal/model"
	"zmora/internal/store"
)

// Fills in the pages for one person. Everything read from the engine passes
// through scope.sees before it goes on a page.

// scope is what somebody may look at and has chosen to.
type scope struct {
	me      model.Person
	showing string // "" for everything they may see
}

func (s scope) sees(profile string) bool {
	if !s.me.Owner && profile != s.me.Name {
		return false
	}
	return s.showing == "" || s.showing == profile
}

func (s *web) shell(sc scope, title string) Shell {
	e := s.e
	cfg := e.cfg.Settings.Config()
	sh := Shell{App: s.app, Title: title, Seq: e.seqWords(), Halted: e.Halted(), Showing: sc.showing,
		Viewer: Viewer{Name: sc.me.Name, Profile: sc.me.Name, Owner: sc.me.Owner}}
	sh.SetUp = sc.me.Name != "" && (cfg.SetUp[sc.me.Name] || s.ready(cfg, sc.me.Name))
	for _, p := range cfg.People {
		if sc.me.Owner || p.Name == sc.me.Name {
			sh.Profiles = append(sh.Profiles, p.Name)
		}
	}
	for _, t := range e.Tasks() {
		if sc.sees(t.Profile) && (t.State == core.StateWaiting || e.needsPerson(t)) {
			sh.Needs++
		}
	}
	sh.NeedsWork = e.workWaits(sc.who())
	if m, on := e.ModeOf(sc.me.Name); on != core.ModeAsk {
		sh.Mode = m
	} else if yoloEnded(m, on) {
		sh.YoloEnded = m.Until
	}
	sh.Local = s.engine(cfg, sc)
	return sh
}

// ready: this person has a tier that something can run on.
func (s *web) ready(cfg model.Config, person string) bool {
	return slices.ContainsFunc(model.Tiers, func(tier string) bool { return len(cfg.Chains[person][tier].Steps) > 0 })
}

func (e *Engine) needsPerson(t core.Task) bool {
	// A transient block (model, hand, cut off) is retried and then expired
	// by itself (stale.go); it does not wait on a person.
	return t.State == core.StateBlocked && core.Settled(t) && !e.orphaned(t) &&
		!core.TransientBlock(t.Reason)
}

func stamp(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// engine is the first free server this person can use, if any.
func (s *web) engine(cfg model.Config, sc scope) LocalEngine {
	for _, st := range s.e.model.Statuses() {
		p, ok := cfg.Provider(st.ID)
		if k, _ := model.KindOf(p.Kind); !ok || p.Off || !k.Local || p.Bills() != model.Free || !p.MayUse(sc.me.Name) {
			continue
		}
		l := LocalEngine{Name: p.Name, Detail: st.Detail, Since: stamp(st.Since), Mode: "unknown"}
		if st.State == "busy" || st.State == "asleep" {
			l.Label = st.Word // any other word is one nobody said the meaning of
		}
		if slices.Contains([]string{"ready", "busy", "asleep", "down"}, st.State) {
			l.Mode = st.State
		}
		tiers := slices.Clone(model.Tiers)
		for _, r := range model.Roles {
			tiers = append(tiers, r.ID)
		}
		for _, tier := range tiers {
			for _, step := range cfg.Chains[sc.me.Name][tier].Steps {
				if l.Model == "" && step.Provider == p.ID {
					l.Model = step.Model
				}
			}
		}
		return l
	}
	return LocalEngine{Mode: "none"}
}

// rows puts tasks in order, newest first, with children under their parent.
func rows(ts []core.Task) (queued, running, ended []Row) {
	known := map[string]bool{}
	for _, t := range ts {
		known[t.ID] = true
	}
	kids := map[string][]core.Task{}
	var top []core.Task
	for _, t := range ts {
		if p := t.Spec.ParentID; known[p] {
			kids[p] = append(kids[p], t)
		} else {
			top = append(top, t)
		}
	}
	slices.Reverse(top)
	slices.SortStableFunc(top, func(a, b core.Task) int { return cmp.Compare(b.CreatedAt, a.CreatedAt) })
	var walk func(t core.Task, depth int) []Row
	walk = func(t core.Task, depth int) []Row {
		reason := cmp.Or(t.Held, staleNote(t))
		if !t.Terminal() {
			// The row says what the task is actually doing, not just
			// its state word: waiting to be claimed, waiting on
			// helpers, running a named tool. Presence is added by
			// the board, which knows the seats.
			reason = liveStatus(t, liveFacts{Children: kids[t.ID]})
		}
		out := []Row{{T: t, Depth: depth, Cost: t.Usage.CostUSD + t.ChildCost, Children: len(kids[t.ID]), Reason: reason, TokIn: t.Usage.TokensIn, TokOut: t.Usage.TokensOut}}
		live := t.Usage.CostUSD // a helper's cost reaches its parent's record only when it ends
		for _, k := range kids[t.ID] {
			below := walk(k, depth+1)
			live += below[0].Cost
			out = append(out, below...)
		}
		out[0].Cost = max(out[0].Cost, live)
		for _, r := range out[1:] {
			switch r.T.State {
			case core.StateRunning:
				out[0].Below.Working++
			case core.StateQueued:
				out[0].Below.Queued++
			case core.StateWaiting, core.StateBlocked:
				out[0].Below.Waiting++
			case core.StateDone:
				out[0].Below.Done++
			case core.StateFailed:
				out[0].Below.Failed++
			}
		}
		return out
	}
	for _, t := range top {
		r := walk(t, 0)
		live := slices.ContainsFunc(r, func(r Row) bool { return !r.T.Terminal() })
		switch {
		case !live:
			ended = append(ended, r...)
		case t.State == core.StateQueued:
			queued = append(queued, r...)
		default:
			running = append(running, r...)
		}
	}
	return queued, running, ended
}

func (s *web) board(ctx context.Context, sc scope) BoardPage {
	e := s.e
	p := BoardPage{Shell: s.shell(sc, "Board"), Notices: s.notices(sc, 10), Slots: s.slots(sc), Logins: s.logins(sc), Paid: s.paid(sc), Projects: projectRefs(e.cfg.Settings.Projects(sc.me.Name)), Estimate: estimateFrom(e.Tasks(), stamp(time.Now().AddDate(0, 0, -uiCostDays)), sc.sees).Words()}
	var ts []core.Task
	for _, t := range e.Tasks() {
		if !sc.sees(t.Profile) {
			continue
		}
		ts = append(ts, t)
		if t.State == core.StateWaiting {
			p.Pending = append(p.Pending, t)
		} else if e.needsPerson(t) {
			p.Decide = append(p.Decide, t)
		}
	}
	p.Queued, p.Running, p.Ended = rows(ts)
	for _, list := range [][]Row{p.Queued, p.Running} {
		for i := range list {
			if list[i].T.Spec.External && !list[i].T.Terminal() {
				list[i].Reason = liveStatus(list[i].T, e.liveFactsOf(list[i].T, ts, p.Shell.Halted != nil))
			}
		}
	}
	p.Ended = p.Ended[:min(len(p.Ended), 200)]
	if ev, err := e.lastRecovery(); err == nil && ev != nil {
		var rec Recovery
		if json.Unmarshal(ev.Payload, &rec) == nil {
			rec.Items = slices.DeleteFunc(rec.Items, func(i RecoveryItem) bool {
				t, ok := e.Task(i.TaskID)
				return !ok || !sc.sees(t.Profile)
			})
			p.Recovery, p.RecoveredAt = &rec, ev.TS
		}
	}
	p.Hand, p.HandDown = s.hand(ctx)
	p.Hands = s.e.handViews(sc.me)
	costs, err := s.costRows(sc)
	if err != nil {
		p.Error = err.Error()
	}
	free := 0
	for _, c := range costs {
		if c.Day != today() {
			continue
		}
		p.TodayUSD += c.CostUSD
		p.TodayEstimated = p.TodayEstimated || c.EstimatedCalls > 0
		p.CallsToday += c.Calls
		if c.Billing == model.Free {
			free += c.Calls
		}
	}
	if p.CallsToday > 0 {
		p.LocalShare = 100 * free / p.CallsToday
	}
	return p
}

func today() string { return time.Now().Format("2006-01-02") }

func (s *web) notices(sc scope, n int) (out []NoticeItem) {
	for _, x := range s.e.Notices() {
		if x.Kind == hookEnded {
			continue // for a webhook only; the board shows what ended
		}
		if (sc.sees(x.Profile) || (x.Profile == "" || x.Profile == "system") && sc.me.Owner) && len(out) < n {
			out = append(out, x)
		}
	}
	return out
}

func (s *web) hand(ctx context.Context) (string, bool) {
	h, err := s.e.hello(ctx, s.e.firstHand())
	if err != nil {
		return "not reachable: " + err.Error(), true
	}
	return fmt.Sprintf("%s, works in %s", h.Name, h.Dir), false
}

func (s *web) logins(sc scope) (out []model.Status) {
	for _, st := range s.e.model.Statuses() {
		if sc.sees(st.Owner) && st.Billing != model.Free && st.State != "off" {
			out = append(out, st)
		}
	}
	return out
}

func (s *web) slots(sc scope) (out []SlotUse) {
	cfg := s.e.cfg.Settings.Config()
	byProvider := map[string]providerSlots{}
	states, _ := s.e.slotState(sc.me.Name)
	for _, ps := range states {
		byProvider[ps.Provider] = ps
	}
	waiting := map[string]int{}
	why := map[string]string{}
	for _, t := range s.e.Tasks() {
		if t.State != core.StateQueued || t.Spec.External || !sc.sees(t.Profile) {
			continue
		}
		for _, step := range cfg.Chain(t.Profile, t.Tier).Steps[:min(1, len(cfg.Chain(t.Profile, t.Tier).Steps))] {
			waiting[step.Provider]++
			why[step.Provider] = cmp.Or(why[step.Provider], t.Held)
		}
	}
	for _, p := range cfg.Providers {
		inUse, name := false, ""
		for person, chains := range cfg.Chains {
			for _, chain := range chains {
				for _, step := range chain.Steps {
					if step.Provider == p.ID && sc.sees(person) {
						inUse, name = true, cmp.Or(name, step.Model)
					}
				}
			}
		}
		if p.Off || !inUse {
			continue
		}
		s.e.mu.Lock()
		used := s.e.busy[p.ID]
		s.e.mu.Unlock()
		k, _ := model.KindOf(p.Kind)
		ps := byProvider[p.ID]
		out = append(out, SlotUse{Provider: p.Name, Local: k.Local && p.Bills() == model.Free, Model: name, Used: used, Total: p.Slots, Queued: max(waiting[p.ID], ps.Queued), WaitingReason: why[p.ID], Waiting: ps.Waiting, Note: ps.Note})
	}
	return out
}

func (s *web) paid(sc scope) (out []Paid) {
	cfg := s.e.cfg.Settings.Config()
	for _, person := range cfg.People {
		if !sc.sees(person.Name) {
			continue
		}
		p := Paid{Profile: person.Name, CapUSD: cfg.DailyUSD[person.Name]}
		for _, x := range cfg.Providers {
			for _, ch := range cfg.Chains[person.Name] {
				if x.Bills() == model.Metered && !slices.Contains(p.Routes, x.Name) && slices.ContainsFunc(ch.Steps, func(st model.Step) bool { return st.Provider == x.ID }) {
					p.Routes = append(p.Routes, x.Name)
				}
			}
		}
		p.SpentUSD, _ = s.e.store.Spent(person.Name, "", "")
		p.Estimated, _ = s.e.store.SpentEstimated(person.Name)
		p.Blocked = p.CapUSD > 0 && p.SpentUSD >= p.CapUSD
		p.Near = p.CapUSD > 0 && !p.Blocked && p.SpentUSD >= nearCap*p.CapUSD
		if len(p.Routes) > 0 || p.SpentUSD > 0 {
			out = append(out, p)
		}
	}
	return out
}

func (s *web) costRows(sc scope) ([]store.CostRow, error) {
	all, err := s.e.store.Costs()
	cfg := s.e.cfg.Settings.Config()
	var out []store.CostRow
	for _, c := range all {
		if sc.sees(c.Profile) {
			if p, ok := cfg.Provider(c.Provider); ok {
				c.Provider = p.Name
			}
			out = append(out, c)
		}
	}
	return out, err
}

func (s *web) costs(sc scope) CostsPage {
	p := CostsPage{Shell: s.shell(sc, "Costs"), Paid: s.paid(sc)}
	var err error
	if p.Rows, err = s.costRows(sc); err != nil {
		p.Error = err.Error()
	}
	if p.Work, err = s.e.Shared(sc.sees, stamp(time.Now().AddDate(0, 0, -uiCostDays))); err != nil {
		p.Error = err.Error()
	}
	since := stamp(time.Now().AddDate(0, 0, -uiCostDays))
	if p.Saved, err = s.e.saved(func(t core.Task) bool { return sc.sees(t.Profile) && t.CreatedAt >= since }); err != nil {
		p.Error = err.Error()
	}
	p.Marks = marks(s.e.Tasks(), sc.sees)
	since30 := stamp(time.Now().AddDate(0, 0, -uiCostDays))
	p.Rollups = costRollups(s.e.Tasks(), since30, sc.sees, func(t core.Task) string {
		if pr, ok := s.e.cfg.Settings.Project(t.Profile, t.Spec.Project); ok {
			return pr.Name
		}
		return t.Spec.Project
	})
	p.Estimate = estimateFrom(s.e.Tasks(), since30, sc.sees).Words()
	days := map[string]*CostDay{}
	for _, c := range p.Rows {
		d := days[c.Day]
		if d == nil {
			d = &CostDay{Day: c.Day}
			days[c.Day] = d
		}
		d.EstimatedCalls += c.EstimatedCalls
		if c.Billing == model.Free {
			d.LocalCalls += c.Calls
			d.LocalTokens += c.TokensIn + c.TokensOut
			continue
		}
		d.CloudCalls += c.Calls
		d.CloudTokens += c.TokensIn + c.TokensOut
		if c.Billing == model.Metered {
			d.PaidUSD += c.CostUSD
			d.PaidEstimatedCalls += c.EstimatedCalls
		} else {
			d.ListUSD += c.CostUSD
		}
	}
	for _, d := range days {
		p.Days = append(p.Days, *d)
	}
	slices.SortFunc(p.Days, func(a, b CostDay) int { return strings.Compare(a.Day, b.Day) })
	return p
}

func (s *web) task(sc scope, t core.Task) TaskPage {
	p := TaskPage{Shell: s.shell(sc, t.Spec.Goal), T: t, Chat: s.chatOf(t), In: s.projectRef(t)}
	if up, ok := s.e.Task(t.Spec.ParentID); ok {
		p.Parent = &up
	}
	s.e.mu.Lock()
	for _, pin := range t.Spec.SkillPins {
		if x, ok := s.e.learned.Skills().ByHash(t.Profile, pin.Hash); ok {
			p.Skills = append(p.Skills, skillItem(s.e.learned.Skills(), t.Profile, x))
		}
	}
	s.e.mu.Unlock()
	var err error
	if p.Events, err = s.e.EventsOf(t); err != nil {
		p.Error = err.Error()
	}
	if p.Saved, err = s.e.saved(func(x core.Task) bool { return x.ID == t.ID }); err != nil {
		p.Error = err.Error()
	}
	under := map[string]int{t.ID: -1}
	for _, c := range s.e.Tasks() { // parents come before their children
		if d, ok := under[c.Spec.ParentID]; ok && c.Spec.ParentID != "" {
			under[c.ID] = d + 1
		}
	}
	var ts []core.Task
	for _, c := range s.e.Tasks() {
		if _, ok := under[c.ID]; ok && c.ID != t.ID {
			ts = append(ts, c)
		}
	}
	q, r, d := rows(ts)
	p.Children = slices.Concat(r, q, d)
	if !t.Terminal() {
		p.Now = liveStatus(t, s.e.liveFactsOf(t, s.e.Tasks(), p.Shell.Halted != nil))
	}
	return p
}

func (s *web) health(r *http.Request, sc scope) HealthPage {
	ctx := r.Context()
	p := HealthPage{Shell: s.shell(sc, "Health"), Logins: s.logins(sc), Slots: s.slots(sc), Paid: s.paid(sc), Notices: s.notices(sc, 50),
		LogBytes: s.e.logBytes(), Uptime: uiSpan(time.Since(s.e.born))}
	p.Record = Record{Days: s.e.cfg.Settings.Config().Keep(), Archives: s.e.archiveBytes()}
	p.Used, p.Backup = s.e.Used(), s.e.backups()
	for _, t := range s.e.Tasks() {
		if p.Record.Tasks++; t.Archive != nil {
			p.Record.Archived++
		}
	}
	if last, when := s.e.LastTidied(); last != nil {
		p.Record.Last, p.Record.Problem = when, last.Error
	}
	p.Update = s.e.updateView(ctx, sc.me.Owner)
	p.Hand, p.HandDown = s.hand(ctx)
	p.Hands = s.e.handViews(sc.me)
	if sc.me.Owner {
		p.Unencrypted, p.Failed = r.TLS == nil && !s.encrypted(), s.tries.day()
	}
	evs, err := s.e.store.OfType(core.EvFallback)
	if err != nil {
		p.Error = err.Error()
	}
	cfg := s.e.cfg.Settings.Config()
	name := func(id string) string {
		if x, ok := cfg.Provider(id); ok {
			return x.Name
		}
		return id
	}
	for _, ev := range slices.Backward(evs) {
		var f core.Fallback
		if json.Unmarshal(ev.Payload, &f) != nil || f.From == f.To || !sc.sees(ev.Profile) || len(p.Fallbacks) == 50 {
			continue
		}
		p.Fallbacks = append(p.Fallbacks, FallbackItem{TS: ev.TS, Goal: uiTier(f.Tier) + " work of " + ev.Profile, From: name(f.From), To: name(f.To), Cause: f.Why, Paid: f.Billing == model.Metered})
	}
	return p
}

func (s *web) schedules(sc scope) SchedulesPage {
	p := SchedulesPage{Shell: s.shell(sc, "Schedules"), Projects: projectRefs(s.e.cfg.Settings.Projects(sc.me.Name))}
	for _, x := range s.e.Schedules("") {
		if !sc.sees(x.Profile) {
			continue
		}
		it := ScheduleItem{ID: x.ID, Profile: x.Profile, Name: x.Name, Cron: x.Cron, Zone: x.Zone, Enabled: x.Enabled, Kind: x.Kind, Last: x.LastRun, LastTask: x.LastTask, LastOutcome: x.LastOutcome}
		if sp, bad := core.ParseBrief(x.Brief); (x.Kind == core.RunsTask || x.Kind == core.RunsHeartbeat) && len(bad) == 0 {
			it.Goal = sp.Goal
		}
		if x.Kind == core.RunsReminder { // its name is the start of its text
			it.Name, it.Once = x.Text, x.Once != ""
		}
		if c, err := cron.Parse(x.Cron, x.Zone); err == nil && x.Enabled {
			it.Next = stamp(c.Next(time.Now()))
		} else if x.Once != "" && x.Enabled {
			it.Next = x.Once
		}
		if t, ok := s.e.Task(x.LastTask); ok && it.LastOutcome == "" {
			it.LastOutcome = liveStatus(t, s.e.liveFactsOf(t, nil, false))
		}
		p.Items = append(p.Items, it)
	}
	return p
}
