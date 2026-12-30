package daemon

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"slices"
	"strings"
	"time"

	"zmora/internal/core"
	"zmora/internal/model"
)

// Trying out a model: small cases with known answers, asked the way real work is.

const trialTime = 5 * time.Minute // for one round

func trialKey(profile, tier, provider, name, effort string) string {
	return strings.Join([]string{profile, tier, provider, name, effort}, "\x00")
}

// Trial is how a model did, if it was tried, and whether it is being tried now.
func (e *Engine) Trial(profile, tier string, s model.Step) (core.ModelTried, bool) {
	k := trialKey(profile, tier, s.Provider, s.Model, s.Effort)
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.tried[k], e.trying[k]
}

// Try starts trying step i of a chain. The result arrives in the log.
func (e *Engine) Try(profile, tier string, i int) error {
	steps := e.cfg.Settings.Config().Chain(profile, tier).Steps
	if i < 0 || i >= len(steps) {
		return fmt.Errorf("there is no such step any more")
	}
	if !e.recovered.Load() || e.life.Err() != nil {
		return fmt.Errorf("it is just starting; try again in a moment")
	}
	if e.Halted() != nil {
		return errHalted
	}
	s := steps[i]
	k := trialKey(profile, tier, s.Provider, s.Model, s.Effort)
	e.mu.Lock()
	on := e.trying[k]
	e.trying[k] = true
	e.mu.Unlock()
	if on {
		return nil
	}
	e.wg.Go(func() {
		ctx, cancel := context.WithTimeout(e.life, trialTime*time.Duration(model.Passes(tier)))
		defer cancel()
		res := e.tryStep(ctx, profile, tier, i, s)
		e.mu.Lock()
		delete(e.trying, k)
		e.mu.Unlock()
		if e.life.Err() == nil {
			if err := e.commit(core.EvModelTried, profile, "", res); err != nil {
				e.fail(err)
			}
			if tier == core.RoleMemory && res.Of > 0 && !res.Fit && res.Error == "" {
				if err := e.readElsewhere(profile, s, res); err != nil {
					e.noteChange(profile, "could not give memory to the models for small work: %s", err) // it stays paused, which its card says
				}
			}
			if tier == core.RoleMemory && res.Fit {
				e.readWaiting(profile)
			}
		}
	})
	return nil
}

// readElsewhere gives memory to the small tier when the local model it uses by
// default did badly. It never overrules a person's choice, and never moves the
// work to something billed by use: then it waits, and says so.
func (e *Engine) readElsewhere(profile string, s model.Step, res core.ModelTried) error {
	moved := false
	err := e.cfg.Settings.Update(func(c *model.Config) error {
		if c.Follows(profile, core.RoleMemory) != core.TierHelpers || len(c.Chains[profile][core.TierSmall].Steps) == 0 {
			return nil
		}
		light := c.Chain(profile, core.TierSmall)
		steps := slices.DeleteFunc(slices.Clone(light.Steps), func(x model.Step) bool {
			p, _ := c.Provider(x.Provider)
			return p.Bills() == model.Metered || x.Provider == s.Provider && x.Model == s.Model
		})
		if len(steps) == 0 {
			return nil
		}
		ch := c.Chains[profile][core.RoleMemory]
		ch.Steps, ch.OnFallback = steps, light.OnFallback
		c.Chains[profile][core.RoleMemory] = ch
		moved = true
		return nil
	}, nil)
	if err != nil || !moved {
		return err
	}
	return e.noteChange(profile, "memory of %s is now read on the models for small work, because %s got only %d of %d right in its test", profile, s.Model, res.Right, res.Of)
}

func (e *Engine) tryStep(ctx context.Context, profile, tier string, i int, s model.Step) (res core.ModelTried) {
	res = core.ModelTried{Tier: tier, Provider: s.Provider, Model: s.Model, Effort: s.Effort}
	began := time.Now()
	defer func() { res.TookMS = time.Since(began).Milliseconds() }()
	if tier == core.RoleEmbed {
		e.tryEmbedding(ctx, profile, i, &res)
		return res
	}
	res.Rounds = model.Passes(tier)
	for res.Passed < res.Rounds {
		right, of := res.Right, res.Of
		if err := e.tryRound(ctx, profile, tier, i, s, &res); err != nil {
			res.Error = short(err.Error(), 300)
			return res
		}
		// What it makes up counts over all rounds: one is a slip, two are a habit.
		if !model.Enough(res.Right-right, res.Of-of, res.Untrue) {
			return res // one bad round is enough
		}
		res.Passed++
	}
	res.Fit = true
	return res
}

// tryRound asks every case once and adds up how it went. An error means that it could
// not be asked, which says nothing about the model.
func (e *Engine) tryRound(ctx context.Context, profile, tier string, i int, s model.Step, res *core.ModelTried) error {
	for _, c := range model.Trials(profile, tier, res.Passed+1) {
		ch, err := e.pick(c.Task, tier, i, s)
		if err != nil {
			return err
		}
		req := core.ModelRequested{Step: 1, Attempt: 1, Tier: tier, Model: ch.Model, Plan: ch.Plan}
		t := c.Task
		t.Steps = []core.Step{{N: 1, Attempts: 1, Open: true}}
		var rep model.Reply
		for range 2 { // a reply that cannot be read is asked for again, as in real work
			t0 := time.Now()
			rep, err = e.model.Call(ctx, t, req)
			rep.Usage.LatencyMS = time.Since(t0).Milliseconds()
			if err := e.used(profile, req, rep.Usage, "trying out a model", err); err != nil {
				return err
			}
			res.CostUSD += rep.Usage.CostUSD
			res.Tokens += rep.Usage.TokensIn + rep.Usage.TokensOut
			if err != nil {
				e.sayGone(profile, err, nil)
				return err
			}
			if rep.Action.Kind != core.ActInvalid {
				break
			}
		}
		right, wrong := c.Mark(rep.Action)
		res.Right, res.Of = res.Right+right, res.Of+c.Of
		if c.False != nil {
			res.Untrue += c.False(rep.Action)
		}
		for _, w := range wrong {
			if len(res.Wrong) < 6 {
				res.Wrong = append(res.Wrong, short(w, 240))
			}
		}
	}
	return nil
}

// pick plans the call. The chain may have been changed since the button was drawn.
func (e *Engine) pick(t core.Task, tier string, i int, s model.Step) (model.Choice, error) {
	e.booking.Lock()
	defer e.booking.Unlock()
	c, err := e.cfg.Settings.Pick(t, tier, i, e.store.Spent)
	if err == nil && (c.Provider != s.Provider || c.Model != s.Model) {
		err = fmt.Errorf("the order was changed meanwhile")
	}
	return c, err
}

// used accounts for a call outside any task.
func (e *Engine) used(profile string, req core.ModelRequested, u core.Usage, what string, callErr error) error {
	if callErr != nil && u.TokensIn == 0 && u.CostUSD == 0 {
		return nil
	}
	p := core.ModelUsed{Tier: req.Tier, Model: req.Model, Plan: req.Plan, Usage: u, For: what}
	if callErr != nil {
		p.Error = short(callErr.Error(), 300)
	}
	return e.commit(core.EvModelUsed, profile, "", p)
}

// Pairs that mean the same in other words, two of them in two languages.
var samePairs = [][2]string{
	{"The nightly backup failed because the disk was full.", "There was no space left, so last night's data was not saved."},
	{"Ines wants invoices sent as PDF.", "Send bills to Ines in PDF format."},
	{"The web server listens on port 8443.", "Der Webserver ist auf Port 8443 erreichbar."},
	{"Do not deploy anything over the holidays.", "Between Christmas and New Year, releases are frozen."},
	{"The garage sensor reports in Fahrenheit.", "Temperatures from the car shed are not in Celsius."},
	{"The cat has to take a pill every morning.", "Medicine for our pet: once a day at breakfast."},
}

func (e *Engine) tryEmbedding(ctx context.Context, profile string, i int, res *core.ModelTried) {
	s := model.Step{Provider: res.Provider, Model: res.Model}
	c, err := e.pick(core.Task{Profile: profile, Tier: core.RoleEmbed}, core.RoleEmbed, i, s)
	if err != nil {
		res.Error = err.Error()
		return
	}
	var texts []string
	for _, p := range samePairs {
		texts = append(texts, p[0], p[1])
	}
	req := core.ModelRequested{Tier: core.RoleEmbed, Model: c.Model, Plan: c.Plan}
	vs, u, err := e.model.Embed(ctx, profile, req, texts)
	if err := e.used(profile, req, u, "trying out a model", err); err != nil {
		res.Error = err.Error()
		return
	}
	res.CostUSD, res.Tokens = u.CostUSD, u.TokensIn
	if err != nil {
		e.sayGone(profile, err, nil)
		res.Error = short(err.Error(), 300)
		return
	}
	for a := range texts {
		best := -1
		for b := range texts {
			if b != a && (best < 0 || cosine(vs[a], vs[b]) > cosine(vs[a], vs[best])) {
				best = b
			}
		}
		if res.Of++; best == a^1 {
			res.Right++
		} else {
			res.Wrong = append(res.Wrong, fmt.Sprintf("thought %q was closer to %q", texts[a], texts[best]))
		}
	}
	res.Wrong = res.Wrong[:min(len(res.Wrong), 6)]
	res.Fit = model.Enough(res.Right, res.Of, res.Untrue)
}

func cosine(a, b []float32) float64 {
	var ab, aa, bb float64
	for i := range min(len(a), len(b)) {
		ab += float64(a[i]) * float64(b[i])
		aa += float64(a[i]) * float64(a[i])
		bb += float64(b[i]) * float64(b[i])
	}
	if aa == 0 || bb == 0 {
		return 0
	}
	return ab / math.Sqrt(aa*bb)
}

// unfit says why a model may not do this work: it did badly when it was tried, and
// nobody said to use it anyway, or it is free to try and was not tried yet. Only
// reading for memory is held to that. What it gets wrong is believed later, and nobody
// looks at it first.
func (e *Engine) unfit(profile, tier string, s model.Step) string {
	if tier != core.RoleMemory {
		return ""
	}
	r, on := e.Trial(profile, tier, s)
	switch {
	case r.Fit || r.Accepted != "":
		return ""
	case r.Of > 0:
		return fmt.Sprintf("%s got %d of %d right when it was tried for reading into memory, and passed %d of the %d rounds in a row that it takes. Choose another model under Providers, or say there that this one is to be used anyway", s.Model, r.Right, r.Of, r.Passed, r.Rounds)
	case on:
		return s.Model + " is being tested for reading into memory. It reads nothing before it has passed"
	}
	// Testing a model that costs something is up to the person.
	if p, ok := e.cfg.Settings.Config().Provider(s.Provider); ok && p.Bills() == model.Free {
		return s.Model + " was not tested yet for reading into memory. It reads nothing before it has passed; the test starts by itself, or under Providers"
	}
	return ""
}

// unfitNow is unfit for the model a role would use at this moment.
func (e *Engine) unfitNow(profile, tier string) string {
	c, err := e.model.Choose(core.Task{Profile: profile, Tier: tier, Spec: core.Spec{Lifetime: core.Board}}, tier, e.store.Spent)
	if err != nil {
		// None can be reached now. The work may wait for one that will do, but not for
		// one that may not do it.
		var first string
		for _, s := range e.cfg.Settings.Config().Chain(profile, tier).Steps {
			why := e.unfit(profile, tier, s)
			if why == "" {
				return ""
			}
			first = cmp.Or(first, why)
		}
		return first
	}
	return e.unfit(profile, tier, model.Step{Provider: c.Provider, Model: c.Model, Effort: c.Plan.Effort})
}

// Accept has a person take a model for a role although it did badly.
func (e *Engine) Accept(profile, tier string, i int) error {
	steps := e.cfg.Settings.Config().Chain(profile, tier).Steps
	if i < 0 || i >= len(steps) {
		return fmt.Errorf("there is no such step any more")
	}
	r, _ := e.Trial(profile, tier, steps[i])
	if r.Of == 0 {
		return fmt.Errorf("it was not tried yet")
	}
	r.Accepted, r.Error = profile, "" // the result stands, whatever came of trying again
	return e.commit(core.EvModelTried, profile, "", r)
}

// tryFree tries what a person's memory is read with as soon as it is known, if that
// costs nothing: a model that guesses should be found out before it fills memory.
func (e *Engine) tryFree(profile string) {
	cfg := e.cfg.Settings.Config()
	if !cfg.Does(profile, core.RoleMemory) {
		return
	}
	for i, s := range cfg.Chain(profile, core.RoleMemory).Steps {
		p, _ := cfg.Provider(s.Provider)
		if r, _ := e.Trial(profile, core.RoleMemory, s); p.Bills() == model.Free && r.Of == 0 && !p.Off {
			e.Try(profile, core.RoleMemory, i)
		}
	}
}

// tryFreeAll is tryFree for everyone, at startup: a chain changed while the
// daemon was down (an update, a config edit, a new effort setting) must not
// leave memory paused on a model whose test never starts. The card promises
// "the test starts by itself" — startup is where that promise is kept.
func (e *Engine) tryFreeAll() {
	for _, p := range e.cfg.Settings.Config().People {
		e.tryFree(p.Name)
	}
}

func (e *Engine) observeTrial(profile, ts string, p core.ModelTried) {
	k := trialKey(profile, p.Tier, p.Provider, p.Model, p.Effort)
	p.At = ts
	need := model.Passes(p.Tier)
	switch old := e.tried[k]; {
	case p.Error != "" && old.Of > 0:
		// Not reaching it says nothing about how good it is, so an earlier result stays.
		old.Error = p.Error
		p = old
	case p.Error != "":
		p.Right, p.Of, p.Untrue, p.Passed, p.Wrong = 0, 0, 0, 0, nil
	case p.Fit && need > 1 && p.Passed < need:
		return // it passed when one round was enough, so it is not tested yet
	}
	p.Rounds = need
	p.Wrong = slices.Clip(p.Wrong)
	e.tried[k] = p
}

// readWaiting reads into memory now what waited for a reader to pass its trial,
// instead of at the next time the schedule is due: on a new install, that is the night.
func (e *Engine) readWaiting(profile string) {
	for _, sc := range e.Schedules(profile) {
		if sc.Kind == core.RunsMemory && sc.Enabled {
			if err := e.RunNow(profile, sc.ID); err != nil && !errors.Is(err, errHalted) {
				log.Printf("zmora daemon: memory for %s did not start after its reader passed: %v", profile, err)
			}
			return
		}
	}
}
