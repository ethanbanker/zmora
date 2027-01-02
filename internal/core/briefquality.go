package core

import (
	"regexp"
	"strings"
)

// Brief quality (Jan 1 2027, Ethan: "it's not giving detailed enough
// instructions... last time it just said something along the lines of
// get pictures of dogs"). Measured on the live log that day: 300
// delegated briefs, median 92 chars, longest 414, 181 under 100 chars.
// Almost all were trivial slices (arithmetic, pings, JSON tests) where
// one line is right — but the prompt's only example was "Count lines
// in a.txt", so a substantial brief came out the same shape: the dog
// brief named the tool and the return shape, yet carried no context,
// no count, and no selection bar, and the gallery that came back had
// collages and breed-listicle thumbnails in it.
//
// A worker starts blind: it cannot see the conversation. A substantial
// brief — tool-using, file-changing, account/host work, or judgment
// work — must therefore carry the pieces a blind worker needs, in
// labelled lines or plain prose. A thin one is refused at delegate
// time with the missing pieces named, so the orchestrator rewrites it
// in the same round instead of the worker guessing. Trivial exact
// slices (answer-only, a ping, arithmetic, extraction with its input
// and format in the brief) are exempt: padding those would only slow
// the swarm. Replay never re-judges old briefs; this gates live
// delegation only.

var (
	briefContextRE    = regexp.MustCompile(`(?i)\b(context|person asked|they asked|user asked|because|so that|why:|background)\b`)
	briefInputsRE     = regexp.MustCompile(`(?i)\b(inputs?|given|exact(ly)? (this|these|the following)|values?|paths?|files?|links?|decisions?|from the conversation)\b|https?://|\b[\w./-]+\.[a-z]{1,5}\b`)
	briefToolRE       = regexp.MustCompile(`(?i)\b(no tool|image_search|web_search|web_get|file_read|file_write|file_edit|file_list|file_search|document_make|document_read|image_edit|transcribe|speak|shell|weather|browse|browse_act|tool_catalogue|platform|task_timeline|site_publish|note_search|kb_search|recall)\b`)
	briefBoundsRE     = regexp.MustCompile(`(?i)\b\d+\b|\b(at most|at least|up to|between|within|each|every|all)\b`)
	briefConstraintRE = regexp.MustCompile(`(?i)\b(constraints?|do not|don't|never|must not|avoid|out of scope|no files|read-only|change nothing|only)\b`)
	briefQualityRE    = regexp.MustCompile(`(?i)\b(done when|quality|accurate|exact|complete|relevant|current|varied|no duplicates?|drop|unrelated|off-putting|prefer|selection|bar:|must (be|have|include|show)|check(ed)? (that|for))\b`)
	briefReturnRE     = regexp.MustCompile(`(?i)\b(return|reply|summary|format|exactly|json|gallery block|list|table|report)\b`)
	briefEvidenceRE   = regexp.MustCompile(`(?i)\b(evidence|verify|verification|check|test|prove|confirm|source|links?|paths?|command)\b`)
	briefBlockedRE    = regexp.MustCompile(`(?i)\b(blocked if|if .*missing|if .*fail|say so|report .*instead|escalate|do not guess|never guess)\b`)
)

// BriefQuality scores a brief on the nine pieces a blind worker needs
// and names the missing ones. substantial is false for a trivial exact
// slice, which needs no score.
func BriefQuality(sp Spec) (score int, missing []string, substantial bool) {
	if !substantialBrief(sp) {
		return 9, nil, false
	}
	text := sp.Goal + "\n" + sp.Brief
	// The verification field is part of the brief a worker sees.
	evidence := briefEvidenceRE.MatchString(text) ||
		strings.TrimSpace(strings.TrimPrefix(sp.Verification, "$")) != ""
	// A named scope narrower than the whole workspace is a bound.
	bounds := briefBoundsRE.MatchString(text)
	for _, p := range sp.Scope {
		if p != "." && p != "" {
			bounds = true
		}
	}
	for _, d := range []struct {
		name string
		ok   bool
	}{
		{"context (who asked, why, what it is for)", briefContextRE.MatchString(text)},
		{"inputs (exact values, paths, links and decisions from the conversation, copied in)", briefInputsRE.MatchString(text)},
		{"tool/route (name the exact tool or route when one is known)", briefToolRE.MatchString(text)},
		{"bounds (how many, how far, which files or dates)", bounds},
		{"constraints (what not to do, what is out of scope)", briefConstraintRE.MatchString(text)},
		{"quality bar (what good looks like, what to drop or avoid)", briefQualityRE.MatchString(text)},
		{"return shape (exactly what comes back)", briefReturnRE.MatchString(text)},
		{"evidence (what proves it, sources or check)", evidence},
		{"blocked condition (what to report instead of guessing)", briefBlockedRE.MatchString(text)},
	} {
		if d.ok {
			score++
		} else {
			missing = append(missing, d.name)
		}
	}
	return score, missing, true
}

// substantialBrief: work a blind worker can get wrong in ways a thin
// brief causes. Everything else is a trivial exact slice.
func substantialBrief(sp Spec) bool {
	if sp.AnswerOnly {
		return false
	}
	for _, c := range sp.Capabilities {
		switch c {
		case "external-read", "web-read", ClassExternalWrite, CapAccounts, CapHost, CapConnect:
			return true
		}
	}
	if sp.Output != "" && sp.Output != ReadOnly {
		// Writing a file whose exact content the brief carries, with
		// a command check, is mechanical; changing code or prose is not.
		if VerifyCommand(sp) != "" && strings.Contains(strings.ToLower(sp.Brief), "exactly") {
			return false
		}
		return true
	}
	switch NormalizeTier(sp.Tier) {
	case TierOrchestrator, TierDeep:
		return true
	}
	if in(sp.Playbook, judgment) {
		return true
	}
	// A read-only helper slice with no outside reach is the swarm's
	// bread and butter; its input and format ride in the brief.
	return false
}

// SubstantialWork is substantialBrief for callers outside core: the
// frontier-verification gate uses it to decide which local results a
// strong model reviews before they reach the person.
func SubstantialWork(sp Spec) bool { return substantialBrief(sp) }

// BriefTooThin is the refusal a delegating model gets for a substantial
// brief missing pieces, or "" when the brief may run. Eight of nine
// pieces must be present: one may genuinely not apply, two missing is
// the worker guessing.
var briefReviewRE = regexp.MustCompile(`(?i)\b(review(er|ed)?|judge|independent(ly)? (check|review|verify)|second (worker|agent|model)|documenter|evidence (pack|worker))\b`)
var briefCodeRE = regexp.MustCompile(`(?i)\b(commit|merge|land|deploy|release|push)\b|\.(go|py|js|ts|tsx|rs|java|c|cpp|sh)\b`)

// CodeReviewMissing: substantial code/commit work whose brief names no
// independent review. Ethan, Jan 1 2027: questionable code committed
// unreviewed is unacceptable — the producer returns the change, a
// reviewer on another lane passes it, only then commit/land.
func CodeReviewMissing(sp Spec) bool {
	if !substantialBrief(sp) {
		return false
	}
	text := sp.Goal + "\n" + sp.Brief + "\n" + sp.Output
	if !briefCodeRE.MatchString(text) {
		return false
	}
	return !briefReviewRE.MatchString(text)
}

func BriefTooThin(sp Spec) string {
	score, missing, substantial := BriefQuality(sp)
	if CodeReviewMissing(sp) {
		return "brief: code/commit work needs an independent review plan — name the reviewer worker (different lane than the producer, briefed against the ask and the diff, not the producer summary) and say the producer does not commit/merge/land/deploy before reviewer pass; add a documenter/evidence worker where it earns its slot"
	}
	if !substantial || score >= 8 {
		return ""
	}
	return "brief: too thin for a worker that cannot see this conversation — missing " +
		strings.Join(missing, "; ") +
		". Rewrite it with labelled lines (Context / Task / Inputs / Tools / Constraints / Done when / Return / Blocked if), copying exact values, paths and decisions in; do not bounce this back to the person"
}
