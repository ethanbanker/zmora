package core

import "strings"

// Roles are the harness's own work, each with its own choice of provider and
// model. A model call for such work has the role as its tier, so its cost, its
// fallbacks and its limits are counted apart from everything else.
const (
	RoleMemory  = "memory"    // reads finished tasks for facts
	RoleMerge   = "merge"     // finds facts that say the same
	RoleRecall  = "recall"    // picks what a task should be reminded of
	RoleSummary = "summary"   // shortens a long history
	RoleJudge   = "judge"     // looks over a result nothing else checks
	RoleTitle   = "title"     // names a task
	RoleSize    = "size"      // tells long work from short before a small model starts on it
	RoleTrouble = "trouble"   // explains what keeps going wrong
	RoleEmbed   = "embedding" // turns text into numbers, to find it by meaning
)

var jobRole = map[string]string{
	JobFacts: RoleMemory, JobMerge: RoleMerge, JobRecall: RoleRecall, JobSummary: RoleSummary,
	JobJudge: RoleJudge, JobTitle: RoleTitle, JobTrouble: RoleTrouble, JobSize: RoleSize,
}

// Role is what the work of a job is set up under.
func (j Job) Role() string { return jobRole[j.Kind] }

// IsRole tells a role from a tier.
func IsRole(tier string) bool {
	for _, r := range jobRole {
		if r == tier {
			return true
		}
	}
	return tier == RoleEmbed
}

// RoleNames is what people call the roles.
var RoleNames = map[string]string{
	RoleMemory:  "Memory reader",
	RoleMerge:   "Memory keeper",
	RoleRecall:  "Memory picker",
	RoleEmbed:   "Search by meaning",
	RoleSummary: "Long task summary",
	RoleJudge:   "Judge",
	RoleTitle:   "Title writer",
	RoleSize:    "Task sorter",
	RoleTrouble: "Problem finder",
}

// TierNames are the kinds of work as people see them: the tier's own
// name, capitalised, so what a person reads is what a brief or a slash
// command takes.
var TierNames = map[string]string{
	TierOrchestrator: "Orchestrator",
	TierHelpers:      "Helpers",
	TierSmall:        "Small",
	TierDeep:         "Deep",
	TierAuto:         "Automatic",
}

// WorkName is what people call a tier or a role, inside a sentence.
func WorkName(id string) string {
	if n := RoleNames[id]; n != "" {
		return strings.ToLower(n)
	}
	if n := TierNames[NormalizeTier(id)]; n != "" {
		return strings.ToLower(n) + " work"
	}
	return id
}
