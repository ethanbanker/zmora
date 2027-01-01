package core

import (
	"encoding/json"
	"regexp"
	"strings"
)

// Answer-only work is a delegated slice whose whole input is in its brief
// and whose whole result is its summary: a fanout extraction, format or
// classification piece. Measured Jan 1, 2027, small models briefed in
// words to use no tools shelled out anyway — the tools were still offered
// — which lost them the answer-only evidence exemption, looped them
// through the judge and escalated trivial slices to the orchestrator.
// So the contract is the harness's, not the brief's prose: a brief may
// say answer_only (with answer_format for the summary's shape), and a
// small/helpers brief that says no tools in words is taken at its word.
// Either way no tool is offered or run, the default judge does not read
// it (the parent that briefed the slice checks the format it asked for),
// and it never escalates by itself: the parent takes the failure or
// re-briefs, openly.

// noToolsRE is a brief saying, in words, that the answer comes from the
// brief alone. Narrow on purpose: "read the file, no tools needed after"
// is not this, and neither is a chat.
var noToolsRE = regexp.MustCompile(`(?i)\b(no tools?|do not use (any )?tools?|don't use (any )?tools?|without (using )?tools?|answer (only )?from (the )?brief|from the brief alone|summary alone|no shell|do not (run|use) (any )?(shell|commands?))\b`)

// AnswerOnlyWork reports whether t runs under the answer-only contract:
// no tools, summary is the result. Explicit in the brief, or inferred
// for a delegated small/helpers slice whose brief says no tools and
// whose shape needs none (read-only, no verification command, no
// evidence fields, no attached files or notes to go and read, no skills
// whose instructions might send it to a tool).
func AnswerOnlyWork(t Task) bool {
	sp := t.Spec
	if sp.Job != nil || sp.Chat || sp.External || sp.IsLead() {
		return false
	}
	if sp.AnswerOnly {
		return true
	}
	if sp.ParentID == "" || sp.Output != ReadOnly || sp.OwnCopy ||
		VerifyCommand(sp) != "" || len(sp.EvidenceFields) > 0 ||
		len(sp.Attached) > 0 || len(sp.Notes) > 0 || len(sp.Skills) > 0 {
		return false
	}
	tier := NormalizeTier(t.Tier)
	if tier == "" || tier == TierAuto {
		tier, _ = TierFor(t)
	}
	if tier != TierHelpers && tier != TierSmall {
		return false
	}
	return noToolsRE.MatchString(sp.Goal + "\n" + sp.Brief)
}

// AnswerFormatProblem checks a completion summary against the brief's
// format contract where the harness can check it itself. "json" (the
// fanout shape) must parse as JSON; any other format text is an
// instruction to the model and the parent's to check, so it passes here.
func AnswerFormatProblem(sp Spec, summary string) string {
	if !strings.EqualFold(strings.TrimSpace(sp.AnswerFormat), "json") {
		return ""
	}
	if !json.Valid([]byte(strings.TrimSpace(summary))) {
		return "summary: the brief asks for json and the summary is not valid json. Reply complete again with the summary as json only, exactly the shape the brief names, nothing before or after it"
	}
	return ""
}
