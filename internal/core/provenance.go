package core

import "strings"

// Provenance is which model actually authored a piece of standing work —
// a skill or a plugin — as opposed to which tier label the task carried.
// A local model can serve worker-tier work on chain fallback or a model
// lock, so the tier label cannot say who wrote it; the serving provider,
// model and how that provider bills can. Standing work written by a
// free/local model is not adopted on standing scope alone: a skill stays
// a proposal and a plugin install cards for a person. Paid-authored work
// (subscription or metered, Claude included) keeps the instant path.
// Records from before provenance was tracked have it empty and are
// grandfathered: they stay as they are, and only new writes are gated.
type Provenance struct {
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model,omitempty"`
	Billing  string `json:"billing,omitempty"` // free, subscription or metered; "" if unknown
}

// Paid says the authoring model was a paid one. Unknown billing is not
// paid: a write whose author cannot be shown to be paid does not get the
// instant path (fail closed, the proposal/card is the safe side).
func (p Provenance) Paid() bool {
	return p.Billing == BillingSubscription || p.Billing == BillingMetered
}

// Free says the authoring model cost nothing — in practice the local one.
func (p Provenance) Free() bool { return p.Billing == BillingFree }

// Known says anything at all was recorded about the author.
func (p Provenance) Known() bool { return p.Provider != "" || p.Model != "" || p.Billing != "" }

// Plain is the provenance in words a person can weigh, like
// "written by qwen4-caldera on steam-engine (free/local)" or
// "written by claude-sonnet on claude-code (paid, subscription)".
// Empty when nothing is known (a grandfathered record).
func (p Provenance) Plain() string {
	if !p.Known() {
		return ""
	}
	who := p.Model
	if who == "" {
		who = "an unnamed model"
	}
	if p.Provider != "" {
		who += " on " + p.Provider
	}
	switch {
	case p.Free():
		return "written by " + who + " (free/local)"
	case p.Paid():
		return "written by " + who + " (paid, " + p.Billing + ")"
	default:
		return "written by " + who + " (billing unknown)"
	}
}

// Authoring is the provenance of the task's latest model reply: the model
// that issued the call being answered, fallbacks included. A tool call is
// authored by the reply that asked for it, not by an earlier step that may
// have run on a different model before a fallback.
func (t Task) Authoring() Provenance {
	for i := len(t.Steps) - 1; i >= 0; i-- {
		s := t.Steps[i]
		if s.Response != nil && s.Response.Model != "" {
			return Provenance{Provider: s.Provider, Model: s.Response.Model, Billing: s.Billing}
		}
	}
	return Provenance{}
}

// CleanProvenance trims a provenance to one-line fields that are safe to
// put in a skill file, a card or a log line. Model and provider names come
// from provider configuration, not from the model, but they end up in
// frontmatter and plain text all the same.
func CleanProvenance(p Provenance) Provenance {
	one := func(s string) string {
		s = strings.Join(strings.Fields(s), " ")
		if len(s) > 120 {
			s = strings.ToValidUTF8(s[:120], "")
		}
		return s
	}
	p.Provider, p.Model = one(p.Provider), one(p.Model)
	switch p.Billing {
	case BillingFree, BillingSubscription, BillingMetered:
	default:
		p.Billing = ""
	}
	return p
}
