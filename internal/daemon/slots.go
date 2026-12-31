package daemon

import (
	"fmt"
	"maps"
	"slices"
	"time"

	"zmora/internal/core"
	"zmora/internal/model"
)

// Slot visibility. Measured Dec 29: the helpers rule allowed 8 concurrent
// helpers while the Steam-Engine provider admitted 4 at a time, and no
// platform output said so — eight admitted helpers looked like eight
// running. Slots are surfaced, never changed here: a provider's configured
// slot count is its owner's setting, and the helpers rule is theirs too.
// What was missing was saying, in one place, admitted vs queued vs waiting,
// for how long, and where the rule and the cap disagree.

type slotWaiting struct {
	Task        string `json:"task"`
	Goal        string `json:"goal,omitempty"`
	Tier        string `json:"tier,omitempty"`
	WaitSeconds int64  `json:"wait_seconds"`
	Why         string `json:"why,omitempty"`
}

type modelSlots struct {
	Model    string `json:"model"`
	Slots    int    `json:"slots"`    // this model's own cap (model_slots)
	Admitted int    `json:"admitted"` // running on it now
}

type providerSlots struct {
	Provider string        `json:"provider"`
	Name     string        `json:"name"`
	Billing  string        `json:"billing"`
	Slots    int           `json:"slots"`    // configured cap: calls admitted at once
	Admitted int           `json:"admitted"` // running on it now
	Queued   int           `json:"queued"`   // waiting for a free slot
	Waiting  []slotWaiting `json:"waiting,omitempty"`
	Models   []modelSlots  `json:"models,omitempty"` // per-model caps, where set
	Note     string        `json:"note,omitempty"`   // rule-vs-cap mismatch, in plain words
}

// slotState is per-provider slots for one person's chains: the cap, how many
// are admitted, who is queued waiting and for how long, and where the
// helpers rule allows more concurrency than the provider admits.
func (e *Engine) slotState(person string) (out []providerSlots, helpersRule int) {
	cfg := e.cfg.Settings.Config()
	helpersRule = cfg.RulesFor(person).Limits.Children()
	// Which providers this person's chains use, and on which tiers.
	usedBy := map[string]bool{}
	for _, ch := range cfg.Chains[person] {
		for _, st := range ch.Steps {
			usedBy[st.Provider] = true
		}
	}
	waiting := map[string][]slotWaiting{}
	for _, t := range e.Tasks() {
		w, provider, ok := e.slotWait(cfg, person, t)
		if !ok || provider == "" {
			continue
		}
		waiting[provider] = append(waiting[provider], w)
	}
	for _, p := range cfg.Providers {
		if p.Off || !usedBy[p.ID] {
			continue
		}
		e.mu.Lock()
		admitted := e.busy[p.ID]
		e.mu.Unlock()
		w := waiting[p.ID]
		slices.SortFunc(w, func(a, b slotWaiting) int {
			if a.WaitSeconds != b.WaitSeconds {
				return int(b.WaitSeconds - a.WaitSeconds) // longest waiting first
			}
			return 0
		})
		ps := providerSlots{Provider: p.ID, Name: p.Name, Billing: p.Bills(),
			Slots: p.Slots, Admitted: admitted, Queued: len(w), Waiting: w}
		for _, m := range slices.Sorted(maps.Keys(p.ModelSlots)) {
			e.mu.Lock()
			on := e.busyModel[modelKey(p.ID, m)]
			e.mu.Unlock()
			ps.Models = append(ps.Models, modelSlots{Model: m, Slots: p.ModelSlots[m], Admitted: on})
		}
		if helpersRule > p.Slots && p.Slots > 0 {
			ps.Note = fmt.Sprintf("helpers allow %d at once, provider slots %d: extra helpers queue for a free slot, they are not refused and do not run in parallel past %d",
				helpersRule, p.Slots, p.Slots)
		}
		out = append(out, ps)
	}
	return out, helpersRule
}

// slotLines is slotState in words, for host_status.
func (e *Engine) slotLines(person string) []string {
	slots, rule := e.slotState(person)
	if len(slots) == 0 {
		return nil
	}
	lines := []string{fmt.Sprintf("helpers: up to %d at once by the helpers rule", rule)}
	for _, ps := range slots {
		line := fmt.Sprintf("slots %s: %d admitted of %d, %d queued", ps.Name, ps.Admitted, ps.Slots, ps.Queued)
		for _, m := range ps.Models {
			lines = append(lines, fmt.Sprintf("slots %s/%s: %d admitted of %d (its own cap; a full model spills queued work to a sibling model of the same provider)", ps.Name, m.Model, m.Admitted, m.Slots))
		}
		if len(ps.Waiting) > 0 {
			line += fmt.Sprintf(" (longest waiting %ds)", ps.Waiting[0].WaitSeconds)
		}
		if ps.Note != "" {
			line += "; " + ps.Note
		}
		lines = append(lines, line)
	}
	return lines
}

// slotWait says whether a task is waiting for a model slot, and on which
// provider. Held tasks are the recorded case; a queued task that has not
// started is waiting too, and used to be invisible here — measured live,
// platform said queued=0 and longest wait 0 while four helpers waited
// (their tier is only set at dispatch, so the chain lookup by t.Tier
// found nothing, and a queued helper the loop had not marked held yet
// counted nowhere). The provider is the first step of the chain it will
// run on: its dispatched tier, or the tier dispatch would choose.
func (e *Engine) slotWait(cfg model.Config, person string, t core.Task) (slotWaiting, string, bool) {
	if t.Terminal() || t.Spec.Lifetime == core.Board || t.Spec.External {
		return slotWaiting{}, "", false
	}
	if t.Profile != person && !e.ownerPerson(person) {
		return slotWaiting{}, "", false
	}
	queued := t.State == core.StateQueued
	if t.Held == "" && !queued {
		return slotWaiting{}, "", false
	}
	tier := t.Tier
	if tier == "" {
		tier, _ = e.startsOn(t)
	}
	steps := cfg.Chain(t.Profile, tier).Steps
	provider := ""
	if len(steps) > 0 {
		provider = steps[0].Provider
	}
	since := at(t.HeldSince)
	if since.IsZero() {
		since = at(t.CreatedAt)
	}
	wait := int64(0)
	if !since.IsZero() {
		wait = max(0, int64(time.Since(since).Seconds()))
	}
	why := t.Held
	if why == "" {
		why = "queued, waiting for a free model slot"
	}
	return slotWaiting{Task: t.ID, Goal: t.Spec.Goal, Tier: tier, WaitSeconds: wait, Why: why}, provider, true
}

// slotTotals is platform's waiting_for_slot / longest_slot_wait_seconds:
// every task slotWait counts, whether or not its provider is in this
// person's chains.
func (e *Engine) slotTotals(person string) (waiting int, longest int64) {
	cfg := e.cfg.Settings.Config()
	for _, t := range e.Tasks() {
		if w, _, ok := e.slotWait(cfg, person, t); ok {
			waiting++
			longest = max(longest, w.WaitSeconds)
		}
	}
	return waiting, longest
}
