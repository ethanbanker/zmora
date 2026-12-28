package core

import (
	"strings"
	"testing"
)

func TestNotesKeepShorthandAndLongNotes(t *testing.T) {
	j := Job{Kind: JobSummary, Items: []JobItem{{ID: "r1", Text: "cat notes/login-todo.txt\ncat notes/search-todo.txt\nport=30639 in /srv/login/app.env\nport=36437 in /srv/search/app.env; login and search and billing"}}}
	for _, good := range []string{
		"The port went from 30639->36437.", "The port went from 30639 → 36437.", "See notes/*-todo.txt for the rest.", "Fix login/search/billing next.",
	} {
		if got, _ := j.Notes(SummaryAnswer{Notes: []string{good}}); strings.Join(got, "|") != good {
			t.Errorf("%q became %q", good, got)
		}
	}
	for _, bad := range []string{
		"The port went from 30639->36438.", "It is in /srv/billing/app.env.", "See notes/*-done.txt now.", "Fix login/search/mailer next.", "It is in login/app.env2.",
	} {
		if got, _ := j.Notes(SummaryAnswer{Notes: []string{bad}}); len(got) != 0 {
			t.Errorf("%q was taken as %q", bad, got)
		}
	}
	long := strings.Repeat("The port of login is 30639. ", 60)
	got, dropped := j.Notes(SummaryAnswer{Notes: []string{long}})
	if dropped != 0 || strings.Join(got, " ") != strings.TrimSpace(long) {
		t.Errorf("a long note became %d with %d dropped", len(got), dropped)
	}
}
