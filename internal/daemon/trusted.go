package daemon

import "zmora/internal/core"

// Trusted execution: an owner's own work runs on the host, not in the jail.
// This is not zero-trust software: the owner asked for the machine to be
// usable, so their tasks (and the helpers and schedules that come of them)
// and tasks started by an owner's full-access agent seat run as the service
// user with the network and the real filesystem. What still asks first is in
// core.CallNeedsApproval: spending, deleting, sending out, other people's
// things, and a root command.
//
// Everybody else stays exactly as before: a non-owner person's tasks, a plain
// agent seat's tasks, and any task that asked to be sandboxed (Spec.Sandboxed,
// for untrusted code) run in the jail, byte for byte.

// ownerPerson: profile is an owner. With nobody set up yet, everything is the
// owner's, as elsewhere.
func (e *Engine) ownerPerson(profile string) bool {
	cfg := e.cfg.Settings.Config()
	if len(cfg.People) == 0 {
		return true
	}
	p, ok := cfg.Person(profile)
	return ok && p.Owner
}

// stampTrusted settles Spec.Trusted for a top-level task being admitted. A
// brief cannot set it (ParseBrief refuses the field); it comes from who the
// task is for. An agent seat's task is trusted only when startByKey found a
// full-access seat of an owner and said so in ByAgent.Full; a plain seat, and
// a full seat of a non-owner, stay sandboxed.
func (e *Engine) stampTrusted(profile string, sp *core.Spec) {
	sp.Trusted = false
	if sp.Sandboxed || sp.Job != nil {
		return
	}
	if sp.Agent != nil {
		sp.Trusted = sp.Agent.Full && e.ownerPerson(profile)
		return
	}
	sp.Trusted = e.ownerPerson(profile)
}

// trustedNow re-checks a task at the moment a call runs: a person who stopped
// being an owner, or a seat whose full access was taken away, does not keep
// the host for the rest of a task that is already running. The approval
// classification was settled when the call was asked for (core), so a call
// that needed no card may still run, but sandboxed.
func (e *Engine) trustedNow(t core.Task) bool {
	if !t.Spec.IsTrusted() || !e.ownerPerson(t.Profile) {
		return false
	}
	if t.Spec.Agent == nil {
		return true
	}
	if e.agentsAll == nil {
		return t.Spec.Agent.Full // no key store wired (tests): the stamp stands
	}
	for _, k := range e.agentsAll() {
		if k.ID == t.Spec.Agent.ID {
			return k.Agent != nil && k.Agent.Full && k.Person == t.Profile
		}
	}
	return false // the seat is gone
}

// ownerCaps are what an owner's chat holds by default, so its helpers can
// inherit them in a brief: reading, work, reading the web, sending out (still
// asked each time), accounts, this machine, and asking to connect an account.
// The chat toggles do not gate an owner; they still gate everybody else.
var ownerCaps = []string{"read", "work", "web-read", core.ClassExternalRead, core.ClassExternalWrite, core.CapAccounts, core.CapHost, core.CapConnect, "memory"}
