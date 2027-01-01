package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"zmora/internal/core"
	"zmora/internal/model"
)

// expiryWarning is how long before a sign-in ends its owner first hears
// about it. It was 72 hours, told once: a fallback expiring in four days
// (measured Jan 1, 2027) gave one easily-missed notice the day before
// the last weekend to fix it. Now a ladder — a week, three days, a day,
// and once it has ended — each stage told once per expiry date, so the
// warning repeats as the deadline stops being abstract without nagging
// between stages. Account checks run every ten minutes, so a stage
// fires within ten minutes of its boundary, and a restart that slept
// through a boundary tells the current stage, not the missed ones.
const expiryWarning = 7 * 24 * time.Hour

// expiryStage is the warning stage a sign-in ending at ends is in at
// now, or "" if it is still more than a week out. The stage names are
// what AuthExpiring records, so a stage told before a restart is not
// told again after it.
func expiryStage(ends, now time.Time) string {
	switch left := ends.Sub(now); {
	case left <= 0:
		return "ended"
	case left <= 24*time.Hour:
		return "day"
	case left <= 72*time.Hour:
		return "days"
	case left <= expiryWarning:
		return "week"
	}
	return ""
}

// toldKey is what the told set remembers for one expiry warning. A
// record from before the ladder has no stage and counts as the
// three-day warning it was, so upgrading does not re-tell that stage;
// the week stage before it is past and the day stage still comes.
func toldKey(provider, expires, stage string) string {
	if stage == "" {
		stage = "days"
	}
	if stage == "shared" {
		expires = "" // told once per provider, whatever the date then was
	}
	return provider + " " + expires + " " + stage
}

// signInFix is what to do about an expiring sign-in, in words that work
// from the notice alone: the sign-in happens in Zmora, in a folder of
// its own, and no terminal command is involved. It used to say "sign in
// again with Claude Code on this machine; the providers page shows the
// command" — stale since the in-Zmora sign-in shipped, and a command on
// the container is exactly what the owner must never need.
func signInFix(shared bool) string {
	fix := "Open Providers in Zmora and sign in again there: it takes a link and the code the sign-in page shows, and Zmora keeps that sign-in in a folder of its own. No terminal command."
	if shared {
		fix += " Signing in again also ends the sharing: this provider moves to its own folder and the other program's copy is left as it is."
	}
	return fix
}

// endUnknown is said of a sign-in that works but does not say when it ends.
const endUnknown = "It is not known when this sign-in ends, so no warning comes before it does."

// errElsewhere: the call needs another provider than the one whose slot is held,
// or none is available just now.
var errElsewhere = errors.New("not on this provider")

func route(profile, tier string) string { return profile + "/" + tier }

// observeProviders folds what is known about providers. Needs mu.
func (e *Engine) observeProviders(ev core.Event) {
	switch ev.Type {
	case core.EvFallback:
		var p core.Fallback
		json.Unmarshal(ev.Payload, &p)
		p.Tier = core.NormalizeTier(p.Tier) // recorded before the rename, maybe
		if p.From == p.To {
			delete(e.routes, route(ev.Profile, p.Tier))
		} else {
			e.routes[route(ev.Profile, p.Tier)] = p.To
		}
	case core.EvModelTried:
		var p core.ModelTried
		json.Unmarshal(ev.Payload, &p)
		p.Tier = core.NormalizeTier(p.Tier)
		e.observeTrial(ev.Profile, ev.TS, p)
	case core.EvAuthExpiring:
		var p core.AuthExpiring
		json.Unmarshal(ev.Payload, &p)
		e.told[toldKey(p.Provider, p.Expires, p.Stage)] = true
	case core.EvSignedIn:
		e.seen[ev.Profile] = ev.TS
	case core.EvSpendStopped:
		e.told[spendKey(ev.Profile, at(ev.TS))] = true
	case core.EvSpendNear:
		e.told[spendNearKey(ev.Profile, at(ev.TS))] = true
	case core.EvScheduleSaved, core.EvScheduleRemoved, core.EvScheduleRan:
		e.observeSchedule(ev)
	}
}

func (e *Engine) setBusy(at seat, fair *share) {
	e.mu.Lock()
	e.busy[at.provider] = fair.used[at.provider]
	e.busyModel[modelKey(at.provider, at.model)] = fair.usedM[modelKey(at.provider, at.model)]
	e.mu.Unlock()
}

func spendKey(profile string, t time.Time) string {
	return "spend " + profile + t.Local().Format(" 2006-01-02")
}

// hold records why a task cannot run just now. The board shows it.
func (e *Engine) hold(t core.Task, why string) error {
	if t.Held != "" {
		return nil
	}
	return ignoreLate(e.commit(core.EvTaskHeld, t.Profile, t.ID, core.Held{Why: why}))
}

func (e *Engine) unhold(t core.Task) error {
	if t.Held == "" {
		return nil
	}
	return ignoreLate(e.commit(core.EvTaskUnheld, t.Profile, t.ID, core.Unheld{WaitedMS: time.Since(at(t.HeldSince)).Milliseconds()}))
}

// ignoreLate: a person ended the task a moment ago.
func ignoreLate(err error) error {
	var late rejected
	if errors.As(err, &late) {
		return nil
	}
	return err
}

// sayRoute records that work moved to another provider of its chain, or back. It is
// said before the call, not after: it may be the one that costs money.
func (e *Engine) sayRoute(profile, tier string, c model.Choice) error {
	e.mu.Lock()
	was := e.routes[route(profile, tier)]
	e.mu.Unlock()
	say := core.Fallback{Tier: tier, From: c.Plan.FallbackFrom, To: c.Provider, Model: c.Model, Billing: c.Plan.Billing, Why: c.Plan.FallbackWhy}
	switch {
	case say.From != "" && was != c.Provider:
	case say.From == "" && was != "":
		say.From = c.Provider
	default:
		return nil
	}
	if say.Billing == "metered" {
		var err error
		if say.SpentUSD, err = e.store.Spent(profile, "", ""); err != nil {
			return err
		}
		say.CallUSD, say.CapUSD = c.Plan.ReservedUSD, e.cfg.Settings.Config().DailyUSD[profile]
	}
	return e.commit(core.EvFallback, profile, "", say)
}

// sayGone records that a provider refused, or asked to be left alone for a while.
func (e *Engine) sayGone(profile string, callErr error, rest *model.Problem) error {
	var gone *model.Problem
	errors.As(callErr, &gone)
	for _, p := range []*model.Problem{gone, rest} {
		if p == nil {
			continue
		}
		var err error
		if p.LoggedOut {
			err = e.authFailed(p.Provider, p.Why)
		} else if time.Now().Before(p.Until) {
			err = e.commit(core.EvLoginRested, profile, "", p)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// budgetDown moves a task that just budget-blocked down to the local free
// tier, when core allows the move and the router says a free step can run
// now. The block itself is already in the record; this adds the move, with
// its reason, so the timeline says both what stopped and why it went on.
// Reports whether it moved. Mid-task this is the same fall-through dispatch
// uses (startsOn): a budget block is not a stop when free work can carry on.
func (e *Engine) budgetDown(id string, emit func(string, any) error) (bool, error) {
	t, ok := e.Task(id)
	if !ok || core.BudgetDownTo(t) == "" {
		return false, nil
	}
	down, why := e.model.BudgetFallthrough(t, t.Tier, e.store.Spent)
	if down == "" {
		return false, nil
	}
	if err := emit(core.EvTaskEscalated, core.Escalated{From: t.Tier, To: down,
		Reason: why + " (" + t.Detail + ")"}); err != nil {
		return false, err
	}
	e.wake()
	return true, nil
}

// book chooses the provider for a call and puts the call in the log.
func (e *Engine) book(id string, at seat, req *core.ModelRequested, emit func(string, any) error) error {
	e.booking.Lock()
	defer e.booking.Unlock()
	t, _ := e.Task(id)
	// Seat affinity where the model has its own cap: a task admitted
	// (or spilled) onto that model stays on it for this drive, instead
	// of re-choosing the saturated first model on every step. If that
	// model can no longer run, the ordinary choice speaks.
	if _, capped := e.model.ModelCap(at.provider, at.model); capped && at.model != "" {
		if c, ok := e.model.PickModel(t, req.Tier, at.provider, at.model, e.store.Spent); ok {
			return e.bookChoice(t, c, req, emit)
		}
	}
	c, err := e.model.Choose(t, req.Tier, e.store.Spent)
	var no *model.Unavailable
	switch {
	case errors.As(err, &no) && no.Hold:
		return errElsewhere
	case err != nil:
		if no != nil && no.OverBudget {
			if err := e.tellSpent(t.Profile, no.Why); err != nil {
				return err
			}
		}
		b := core.Blocked{Reason: core.ReasonModel, Detail: err.Error(), Partial: core.Partial(t)}
		typ := core.EvTaskBlocked
		if no != nil && no.Ask != "" {
			b.Reason = core.ReasonFallback
		} else if no != nil && (no.OverTask || no.OverBudget) {
			typ, b.Reason = core.EvBudgetExceeded, core.ReasonBudget
		}
		if err := emit(typ, b); err != nil {
			return err
		}
		if typ == core.EvBudgetExceeded {
			// A dollar budget block mid-task falls through to the free
			// tier instead of stopping, when one can run.
			if _, err := e.budgetDown(id, emit); err != nil {
				return err
			}
		}
		return errElsewhere
	case c.Provider != at.provider:
		return errElsewhere
	}
	return e.bookChoice(t, c, req, emit)
}

// bookChoice records a chosen call: fitness, route, the request event.
func (e *Engine) bookChoice(t core.Task, c model.Choice, req *core.ModelRequested, emit func(string, any) error) error {
	if why := e.unfit(t.Profile, req.Tier, model.Step{Provider: c.Provider, Model: c.Model, Effort: c.Plan.Effort}); why != "" {
		if err := emit(core.EvTaskBlocked, core.Blocked{Reason: core.ReasonModel, Detail: why, Partial: core.Partial(t)}); err != nil {
			return err
		}
		return errElsewhere
	}
	req.Model, req.Plan = c.Model, c.Plan

	if c.Plan.Billing == "metered" {
		if spent, err := e.store.Spent(t.Profile, "", ""); err == nil {
			if err := e.tellNearCap(t.Profile, spent, c.Plan.ReservedUSD, e.cfg.Settings.Config().DailyUSD[t.Profile]); err != nil {
				return err
			}
		}
	}
	if err := e.sayRoute(t.Profile, req.Tier, c); err != nil {
		return err
	}
	return emit(core.EvModelRequested, *req)
}

// tellSpent warns once a day that a budget is used up.
func (e *Engine) tellSpent(profile, why string) error {
	e.mu.Lock()
	told := e.told[spendKey(profile, time.Now())]
	e.mu.Unlock()
	if told {
		return nil
	}
	return e.commit(core.EvSpendStopped, profile, "", map[string]string{"why": why})
}

func (e *Engine) callModel(ctx context.Context, id string, at seat, req core.ModelRequested, emit func(string, any) error) error {
	t, _ := e.Task(id)
	callCtx, cancel := context.WithDeadline(ctx, e.deadline(t))
	defer cancel()
	// Known before the request is logged, so a kill either prevents it or ends it.
	e.mu.Lock()
	e.calling[id] = cancel
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		delete(e.calling, id)
		e.mu.Unlock()
	}()
	if err := e.book(id, at, &req, emit); err != nil {
		return err
	}
	t, _ = e.Task(id) // now with the step this call answers
	t0 := time.Now()
	var err error
	if t.Given, err = e.given(t); err != nil {
		return err
	}
	if model.FirstCall(t) {
		comp := model.PromptComposition(e.asShown(t), e.model.ViaCLI(req.Provider))
		e.mu.Lock()
		e.promptFirst[req.Tier] = comp
		e.mu.Unlock()
	}
	rep, callErr := e.model.Call(callCtx, e.asShown(t), req)
	if ctx.Err() != nil {
		return nil // stays open in the log; recovery asks again
	}
	if t, _ := e.Task(id); t.State == core.StateKilled {
		return nil
	}
	rep.Usage.LatencyMS = time.Since(t0).Milliseconds()

	var gone *model.Problem
	errors.As(callErr, &gone)
	if err := e.sayGone(t.Profile, callErr, rep.Rest); err != nil {
		return err
	}
	if callErr != nil {
		return emit(core.EvModelFailed, core.ModelFailed{Step: req.Step, Attempt: req.Attempt, Error: callErr.Error(), Usage: rep.Usage, ProviderGone: gone != nil})
	}
	if rep.Model == "" {
		rep.Model = req.Model
	}
	return emit(core.EvModelResponded, core.ModelResponded{Step: req.Step, Attempt: req.Attempt, Model: rep.Model, Action: rep.Action, Usage: rep.Usage})
}

func (e *Engine) authFailed(provider, why string) error {
	for _, s := range e.model.Statuses() {
		if s.ID == provider {
			return e.commit(core.EvAuthFailed, s.Owner, "", map[string]string{"provider": s.ID, "name": s.Name, "detail": why})
		}
	}
	return nil
}

// restoreProviders brings back rest periods and finds out what works now.
func (e *Engine) restoreProviders(ctx context.Context) error {
	evs, err := e.store.OfType(core.EvLoginRested)
	if err != nil {
		return err
	}
	for _, ev := range evs {
		var p model.Problem
		if err := json.Unmarshal(ev.Payload, &p); err != nil {
			return err
		}
		// A rest recorded for one model stays that model's after a restart;
		// widening it to the whole provider would sideline models that
		// never refused.
		if p.Model != "" {
			e.model.RestModel(p.Provider, p.Model, p.Until, p.Why)
		} else {
			e.model.Rest(p.Provider, p.Until, p.Why)
		}
	}
	if err := e.checkServers(ctx); err != nil {
		return err
	}
	return e.checkAccounts(ctx)
}

func every(ctx context.Context, d time.Duration, do func(context.Context) error) error {
	t := time.NewTicker(d)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
			if err := do(ctx); err != nil {
				return err
			}
		}
	}
}

func (e *Engine) watchAccounts(ctx context.Context) error {
	return every(ctx, accountCheck, e.checkAccounts)
}
func (e *Engine) watchServers(ctx context.Context) error {
	return every(ctx, serverCheck, e.checkServers)
}

// checkAccounts records the result only where something changed.
func (e *Engine) checkAccounts(ctx context.Context) error {
	before := map[string]model.Status{}
	for _, s := range e.model.Statuses() {
		before[s.ID] = s
	}
	after := e.model.CheckAll(ctx)
	if ctx.Err() != nil {
		return nil
	}
	return e.recordAccounts(before, after)
}

func (e *Engine) recordAccounts(before map[string]model.Status, after []model.Status) error {
	e.accounts.Lock()
	defer e.accounts.Unlock()
	for _, s := range after {
		var err error
		was := before[s.ID]
		if s.State == "signed-out" && was.State != "signed-out" {
			err = e.authFailed(s.ID, s.Detail)
		} else if s.State == "ready" && !s.Checked.IsZero() && s.Billing != model.Free && (was.State == "signed-out" || was.State == "untested" || was.State == "down") {
			err = e.commit(core.EvAuthChecked, s.Owner, "", s)
		}
		if err != nil {
			return err
		}
		// A possibly-shared sign-in is told once as soon as it is seen,
		// not only near expiry: the renewal that invalidates the other
		// copy can happen any time, and separating it is one sign-in.
		if s.SharedSignIn && s.State != "off" {
			e.mu.Lock()
			toldShared := e.told[toldKey(s.ID, "", "shared")]
			e.mu.Unlock()
			if !toldShared {
				err := e.commit(core.EvAuthExpiring, s.Owner, "", core.AuthExpiring{
					Provider: s.ID, Name: s.Name, Expires: s.Expires, Fix: signInFix(true),
					Stage: "shared", Shared: true})
				if err != nil {
					return err
				}
			}
		}
		ends := at(s.Expires)
		stage := ""
		if s.State != "off" && !ends.IsZero() {
			stage = expiryStage(ends, time.Now())
		}
		unknown := stage == "" && s.EndUnknown()
		if unknown {
			stage = "unknown"
		}
		if stage != "" {
			e.mu.Lock()
			told := e.told[toldKey(s.ID, s.Expires, stage)]
			e.mu.Unlock()
			if !told {
				fix := signInFix(s.SharedSignIn)
				if unknown {
					fix = "If work on it stops, " + fix
				}
				err := e.commit(core.EvAuthExpiring, s.Owner, "", core.AuthExpiring{
					Provider: s.ID, Name: s.Name, Expires: s.Expires, Fix: fix,
					Unknown: unknown, Stage: stage, Shared: s.SharedSignIn})
				if err != nil {
					return err
				}
			}
		}
	}
	e.wake() // something may have been waiting for this
	return nil
}

func (e *Engine) checkServers(ctx context.Context) error {
	for _, m := range e.model.Poll(ctx) {
		if err := e.commit(core.EvEngineMode, "system", "", m); err != nil {
			return err
		}
		e.wake()
	}
	return nil
}

// noteChange puts a change of settings in the log: who and what, never a key.
func (e *Engine) noteChange(by, what string, args ...any) error {
	defer e.wake()
	return e.commit(core.EvSettings, by, "", map[string]string{"what": strings.TrimSpace(fmt.Sprintf(what, args...))})
}
