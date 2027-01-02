package daemon

import "zmora/internal/core"

// Trusted execution: an owner's own work runs on the host, not in the jail.
// This is not zero-trust software: the owner asked for the machine to be
// usable, so their tasks (and the helpers and schedules that come of them)
// and tasks started by an owner's full-access agent seat run as the service
// user with the network and the real filesystem. What still asks first is in
// core.CallNeedsApproval: a broad or destructive shell shape (rm * and its
// kin; ordinary rm in the workspace does not ask), spending, deleting and
// sending out through a dedicated tool, other people's things, and a root
// command.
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
// a full seat of a non-owner, stay sandboxed. An external seat's task is
// never trusted: it runs elsewhere, in that agent's own hands, so host
// execution here is not merely unused, it must not be stamped at all —
// applySeat clears it, and this stamp (which runs after applySeat in
// create) used to put it back for a full external seat.
func (e *Engine) stampTrusted(profile string, sp *core.Spec) {
	sp.Trusted = false
	if sp.Sandboxed || sp.Job != nil || sp.DraftOnly || sp.External {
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
// the host for the rest of a task that is already running. revokedRefusal
// covers the other half: a call that needed no card only because the task
// was trusted must not run card-free in the jail either — a network_shell
// there gets the network and the credential paths, which is exactly what
// its card exists to ask about.
func (e *Engine) trustedNow(t core.Task) bool {
	// External work never runs here, whatever an older log stamped on it.
	if t.Spec.External || !t.Spec.IsTrusted() || !e.ownerPerson(t.Profile) {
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

// revokedRefusal says why a call must not run, or "" when it may. It is
// the revocation taking effect on a running task: stamped trusted, no
// longer trusted now, and the call would have needed a person's yes had
// the task never been trusted (network_shell, host upkeep, sending out,
// a made-up address under today's rules). Ordinary shell in the jail
// needs no card either way and still runs, sandboxed. A call a person
// already said yes to runs: that yes was theirs to give.
func (e *Engine) revokedRefusal(t core.Task, c core.Call) string {
	if !t.Spec.IsTrusted() || e.trustedNow(t) {
		return ""
	}
	if c.Approval != nil && c.Approval.Decision == core.Approve {
		return ""
	}
	plain := t
	plain.Spec.Trusted = false
	plain.Ask = e.asks(plain)
	if !core.CallNeedsApproval(plain, c.ToolRequested) {
		return ""
	}
	return "nothing was run: full access was taken away while this task was running, so " + c.Tool +
		" no longer runs without a person's yes. Work that stays in the sandbox can go on; for this, ask your person, or end blocked saying what needs their yes."
}

// ownerCaps are what an owner's chat holds by default, so its helpers can
// inherit them in a brief: reading, work, reading the web, sending out (still
// asked each time), accounts, this machine, and asking to connect an account.
// The chat toggles do not gate an owner; they still gate everybody else.
var ownerCaps = []string{"read", "work", "web-read", core.ClassExternalRead, core.ClassExternalWrite, core.CapAccounts, core.CapHost, core.CapConnect, "memory"}
