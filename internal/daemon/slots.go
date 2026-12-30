package daemon

import (
	"fmt"
	"slices"
	"time"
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

type providerSlots struct {
	Provider string        `json:"provider"`
	Name     string        `json:"name"`
	Billing  string        `json:"billing"`
	Slots    int           `json:"slots"`    // configured cap: calls admitted at once
	Admitted int           `json:"admitted"` // running on it now
	Queued   int           `json:"queued"`   // waiting for a free slot
	Waiting  []slotWaiting `json:"waiting,omitempty"`
	Note     string        `json:"note,omitempty"` // rule-vs-cap mismatch, in plain words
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
		if t.Terminal() || t.Held == "" {
			continue
		}
		if t.Profile != person && !e.ownerPerson(person) {
			continue
		}
		steps := cfg.Chain(t.Profile, t.Tier).Steps
		if len(steps) == 0 {
			continue
		}
		wait := int64(0)
		if since := at(t.HeldSince); !since.IsZero() {
			wait = int64(time.Since(since).Seconds())
		}
		waiting[steps[0].Provider] = append(waiting[steps[0].Provider],
			slotWaiting{Task: t.ID, Goal: t.Spec.Goal, Tier: t.Tier, WaitSeconds: wait, Why: t.Held})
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
