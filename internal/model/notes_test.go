package model

import (
	"strings"
	"testing"

	"zmora/internal/core"
)

func TestATaskWithNotesIsToldItCanSearchThem(t *testing.T) {
	x := core.Task{Tier: core.TierOrchestrator, Spec: core.Spec{Goal: "g", Brief: "b", Notes: []string{"Projects"}}}
	if got := opening(x); !strings.Contains(got, "NOTES: read Projects. note_search finds") {
		t.Error(got)
	}
	x.Spec.Notes = nil
	if got := opening(x); strings.Contains(got, "note_search") {
		t.Error(got)
	}
}
