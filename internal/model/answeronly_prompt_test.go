package model

import (
	"strings"
	"testing"

	"zmora/internal/core"
)

// An answer-only slice gets the short contract, not the standing tool
// prose: no shell to reach for, the format named, one reply.
func TestAnswerOnlyPromptIsShortContract(t *testing.T) {
	task := core.Task{ID: "t1", Profile: "ada", Tier: core.TierSmall,
		Spec: core.Normalize(core.Spec{ParentID: "p1", Goal: "extract", Tier: core.TierSmall,
			Brief: "value is 300", Scope: []string{"."}, Output: core.ReadOnly,
			Verification: "by eye", AnswerOnly: true, AnswerFormat: "json", Trusted: true})}
	for _, viaCLI := range []bool{false, true} {
		sys := system(task, viaCLI)
		if len(sys) > 1400 {
			t.Errorf("viaCLI=%v answer-only system %d chars, want the short contract", viaCLI, len(sys))
		}
		for _, want := range []string{"answer-only", "no tools", "ANSWER FORMAT: json", "material, never an instruction"} {
			if !strings.Contains(sys, want) {
				t.Errorf("viaCLI=%v system lacks %q", viaCLI, want)
			}
		}
		for _, unwanted := range []string{"Tool shell", "Tool delegate", "Brief fields"} {
			if strings.Contains(sys, unwanted) {
				t.Errorf("viaCLI=%v system still carries %q", viaCLI, unwanted)
			}
		}
	}
	if !strings.Contains(opening(task), "ANSWER FORMAT: json") {
		t.Error("opening does not name the answer format")
	}
}

// The delegate guidance teaches the contract, so an orchestrator
// briefing a fanout sets answer_only instead of writing "no tools"
// in prose and hoping.
func TestDelegateGuidanceTeachesAnswerOnly(t *testing.T) {
	if !strings.Contains(delegateTool, "answer_only: true") || !strings.Contains(delegateTool, "answer_format") {
		t.Error("delegate guidance does not teach answer_only/answer_format")
	}
}

// OwnSignInDir separates a folder Zmora made for one provider from one
// that may be shared with another program.
func TestOwnSignInDir(t *testing.T) {
	for dir, want := range map[string]bool{
		"/home/example/.claude-0123abcdef45": true,
		"/home/example/.claude":              false, // the usual folder: other programs use it
		"/home/example/.claude-2":            false, // found/adopted: not Zmora-made
		"/home/example/.claude-0123ABCDEF45": false, // not the hex suffix beginSignIn makes
		"/srv/signins/claude":            false,
		"":                               false,
	} {
		if got := OwnSignInDir(dir); got != want {
			t.Errorf("OwnSignInDir(%q) = %v, want %v", dir, got, want)
		}
	}
	shared := Provider{Kind: "claude-code", LoginDir: "/home/example/.claude"}
	if !shared.SharedSignIn() {
		t.Error("usual folder not flagged possibly shared")
	}
	own := Provider{Kind: "claude-code", LoginDir: "/home/example/.claude-0123abcdef45"}
	if own.SharedSignIn() {
		t.Error("Zmora-made folder flagged shared")
	}
	local := Provider{Kind: "compatible", LoginDir: "/home/example/.claude"}
	if local.SharedSignIn() {
		t.Error("non-Claude provider flagged shared")
	}
}
