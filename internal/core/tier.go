package core

import "strings"

// The tiers, renamed Dec 30, 2026 so the name says the job: the chat tier
// that decides, delegates and evaluates is the orchestrator (it was
// "worker", while a separate "orchestrator" chain sat unused); the swarm
// of parallel helpers is "helpers" (was "local"); small questions are
// "small" (was "light"). Deep and the harness's own roles (title and the
// rest) keep their names. Routing is unchanged: same chains, same order,
// only the names moved.
//
// The old names still work wherever a person, a brief or another program
// names a tier — briefs, the API, slash commands, chain URLs — and are
// folded to the new name at the door, so nothing stored ever carries
// them. One old name needs care: "orchestrator" used to mean a lead task
// that only delegates and holds no work tools. That is no longer a tier:
// it is Spec.Lead, a mode of an orchestrator task (a /swarm). A stored
// spec from before the rename with tier "orchestrator" and no lead field
// was such a lead; MigrateSpec reads it that way.
const (
	TierOrchestrator = "orchestrator" // chat and judgment work: decides, delegates, evaluates
	TierHelpers      = "helpers"      // simple, checkable work, many at once, mostly on your own hardware
	TierSmall        = "small"        // small questions that need a little judgment, many at once
	TierDeep         = "deep"         // hard problems
	TierAuto         = "auto"         // the harness chooses
)

// tierAliases are the pre-rename names, accepted on input forever.
var tierAliases = map[string]string{
	"worker": TierOrchestrator,
	"chat":   TierOrchestrator,
	"local":  TierHelpers,
	"swarm":  TierHelpers,
	"light":  TierSmall,
}

// NormalizeTier folds a tier name as written by a person, a brief or an
// older version to the name in force. Anything else — a role, "deep",
// "auto", a name nobody knows — comes back as written, for the caller to
// judge.
func NormalizeTier(tier string) string {
	tier = strings.ToLower(strings.TrimSpace(tier))
	if to, ok := tierAliases[tier]; ok {
		return to
	}
	return tier
}

// IsTier says whether tier names a tier (not a role, not "auto").
func IsTier(tier string) bool {
	switch NormalizeTier(tier) {
	case TierOrchestrator, TierHelpers, TierSmall, TierDeep:
		return true
	}
	return false
}

// IsLead: this task only splits work up, hands it out and puts the
// results together; it holds no work tools of its own. Set by the
// harness (a /swarm, a stored lead from before the rename), never by a
// brief. The field is a pointer so a spec stored before the rename,
// which has no lead field at all, can be told from a new orchestrator
// spec that says lead is false: see MigrateSpec.
func (sp Spec) IsLead() bool { return sp.Lead != nil && *sp.Lead }

// SetLead records lead mode explicitly, true or false.
func (sp *Spec) SetLead(lead bool) { sp.Lead = &lead }

// MigrateSpec reads a spec stored before the tier rename: old tier names
// fold to the new ones, and an "orchestrator" spec with no lead field was
// a lead task, so it stays one — on the orchestrator chain, which is
// what the worker chain became. A spec written since the rename always
// carries the lead field (Normalize sets it), so it is read as written.
// Call this only on stored specs (the event log, a saved schedule),
// never on a fresh brief: a brief naming "orchestrator" today means the
// chat tier, with its tools.
func MigrateSpec(sp Spec) Spec {
	if sp.Lead == nil && NormalizeTier(sp.Tier) == TierOrchestrator && strings.EqualFold(strings.TrimSpace(sp.Tier), TierOrchestrator) {
		sp.SetLead(true)
	}
	sp.Tier = NormalizeTier(sp.Tier)
	sp.Failed = NormalizeTier(sp.Failed)
	return sp
}
