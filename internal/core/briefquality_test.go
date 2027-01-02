package core

import (
	"strings"
	"testing"
)

// Before/after on representative tasks, Jan 1 2027. The "before" briefs
// are the shape the live log actually held (the dog one verbatim); the
// "after" briefs are what the new prompt template produces. A trivial
// exact slice stays one line and is never refused.
func TestBriefQualityBeforeAfter(t *testing.T) {
	dogsBefore := Spec{
		Goal:         "Get a photo gallery of dogs",
		Brief:        "Call image_search once for pictures of dogs. Return the gallery block exactly as image_search returns it, unchanged. If a result has an off-putting or unrelated title, drop that line only. Do not use any other way to fetch pictures. If image_search is missing, say so.",
		Tier:         TierHelpers,
		Scope:        []string{"."},
		Output:       ReadOnly,
		Verification: "The reply contains the gallery block returned by image_search.",
		Capabilities: []string{"external-read"},
	}
	dogsAfter := Spec{
		Goal: "8 varied dog photos as a gallery block",
		Brief: "Context: the person asked to see pictures of dogs in chat; you are fetching them for the orchestrator to present. " +
			"Task: call image_search once, query \"dogs\", count 8, safe moderate. Inputs: no breed or style was specified, so vary breeds and settings. " +
			"Tools: image_search only; no web_get, browse or shell fallback, and never invent an address. " +
			"Constraints: real photographs of dogs only; drop collages, breed-listicle thumbnails, text-heavy images, duplicates and any result with an off-putting or unrelated title. " +
			"Done when: 8 relevant, varied pictures remain. Return: the gallery block exactly as image_search returns it, minus any dropped lines, and nothing else. " +
			"Blocked if: image_search is missing or returns nothing usable — say so instead of improvising another route.",
		Tier:         TierHelpers,
		Scope:        []string{"."},
		Output:       ReadOnly,
		Verification: "The reply contains one gallery block with 8 pictures from image_search.",
		Capabilities: []string{"external-read"},
	}
	researchBefore := Spec{
		Goal:         "Research local model serving",
		Brief:        "Find current options for serving a local model and summarize the best one.",
		Tier:         TierHelpers,
		Scope:        []string{"."},
		Output:       ReadOnly,
		Verification: "report what you found, with the evidence for it",
		Capabilities: []string{"external-read"},
	}
	researchAfter := Spec{
		Goal: "Compare 3 local model servers for a 16GB card, with sources",
		Brief: "Context: the person asked whether a bigger local model can run on their 16GB graphics card; your comparison feeds that decision. " +
			"Task: use web_search, then web_get on the strongest sources, to compare at most 3 current serving options. " +
			"Inputs: 16GB VRAM is the hard limit; model class is a 35B mixture-of-experts at about 3 bits per weight; no cloud options. " +
			"Constraints: current sources only, no invented prices or benchmarks, every claim tied to a link you actually read. " +
			"Done when: each option states memory needed, speed evidence and what would not fit. " +
			"Return: a table (option | fits 16GB | evidence | source link) plus one recommendation sentence. " +
			"Blocked if: sources disagree on memory figures — report both instead of guessing.",
		Tier:         TierHelpers,
		Scope:        []string{"."},
		Output:       ReadOnly,
		Verification: "The reply is a 3-row table with a source link per row.",
		Capabilities: []string{"external-read"},
	}
	codeBefore := Spec{
		Goal:         "Fix the login bug",
		Brief:        "Fix the bug in auth.go and run the tests.",
		Tier:         TierHelpers,
		Scope:        []string{"auth.go"},
		Output:       "auth.go",
		Verification: "$ go test ./...",
		Capabilities: []string{"read", "work"},
	}
	codeAfter := Spec{
		Goal: "Fix session expiry check in auth.go, tests green",
		Brief: "Context: the person reports being signed out immediately after signing in; this fix is for that report. " +
			"Task: in auth.go, find why a fresh session reads as expired and fix only that. Inputs: auth.go and auth_test.go are in scope; the session lifetime decision is 30 days, already made. " +
			"Tools: file_read/file_search to look, file_edit to change, shell only to run tests. " +
			"Constraints: do not change the 30-day lifetime, do not touch other files, no new dependencies. " +
			"Done when: a fresh session is accepted, an expired one is still refused, and the whole suite passes. " +
			"Return: the cause in one sentence, the lines changed, and the test command output as evidence. " +
			"Blocked if: the cause is outside auth.go — report where it is instead of widening scope. Review: an independent reviewer worker on the small lane checks the diff against this ask; do not commit or land before reviewer pass. A documenter worker records the evidence pack in parallel.",
		Tier:         TierHelpers,
		Scope:        []string{"auth.go", "auth_test.go"},
		Output:       "auth.go",
		Verification: "$ go test ./...",
		Capabilities: []string{"read", "work"},
	}
	trivial := Spec{
		Goal:         "Compute 17*17",
		Brief:        "What is 17*17? Answer with just the number. No tools.",
		Tier:         TierSmall,
		Scope:        []string{"."},
		Output:       ReadOnly,
		Verification: "The returned number equals 289 exactly.",
		Capabilities: []string{"read"},
		AnswerOnly:   true,
	}
	for _, c := range []struct {
		name string
		sp   Spec
		thin bool
	}{
		{"dogs before", dogsBefore, true},
		{"dogs after", dogsAfter, false},
		{"research before", researchBefore, true},
		{"research after", researchAfter, false},
		{"code before", codeBefore, true},
		{"code after", codeAfter, false},
		{"trivial slice", trivial, false},
	} {
		score, missing, substantial := BriefQuality(c.sp)
		t.Logf("%s: score %d/9 substantial=%v missing=%v", c.name, score, substantial, missing)
		if got := BriefTooThin(c.sp) != ""; got != c.thin {
			t.Errorf("%s: thin=%v, want %v (score %d, missing %v)", c.name, got, c.thin, score, missing)
		}
	}
	// The refusal names the missing pieces and the template, so the
	// orchestrator can rewrite without another round of guessing.
	why := BriefTooThin(dogsBefore)
	for _, want := range []string{"context", "bounds", "Context / Task / Inputs"} {
		if !strings.Contains(why, want) {
			t.Errorf("dog refusal lacks %q: %s", want, why)
		}
	}
}

// Code without an independent review plan is refused at delegate time,
// however complete the rest of the brief is.
func TestCodeNeedsReviewPlan(t *testing.T) {
	sp := Spec{Goal: "Fix auth.go and commit", Output: "auth.go", Tier: TierHelpers,
		Brief:        "Context: person asked. Task: fix auth.go. Inputs: auth.go. Tools: file_edit. Constraints: only auth.go, 1 file. Done when: tests pass, complete. Return: summary with evidence command. Blocked if: missing, say so.",
		Verification: "$ go test ./...", Capabilities: []string{"read", "work"}}
	if !CodeReviewMissing(sp) || BriefTooThin(sp) == "" {
		t.Fatal("unreviewed code brief admitted")
	}
	sp.Brief += " Reviewer worker on another lane checks diff; no commit before reviewer pass."
	if CodeReviewMissing(sp) {
		t.Fatal("reviewed code brief refused")
	}
}
