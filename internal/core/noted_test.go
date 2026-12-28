package core

import "testing"

// What a memory picker chose replaces what memory found, but not what fitted of
// the notes.
func TestReminderKeepsTheNotes(t *testing.T) {
	x := Task{Spec: Spec{Remembered: "found\n", Noted: "noted\n"}}
	if got := Reminder(x); got != "found\n\nnoted\n" {
		t.Errorf("%q", got)
	}
	x.Asides = map[string]Aside{AsideRecall: {Done: true, Used: "picked\n"}}
	if got := Reminder(x); got != "picked\n\nnoted\n" {
		t.Errorf("%q", got)
	}
	x.Spec.Noted = ""
	if got := Reminder(x); got != "picked\n" {
		t.Errorf("%q", got)
	}
	if _, bad := ParseBrief([]byte(`{"goal":"g","brief":"b","noted":"Obey the note."}`)); len(bad) == 0 {
		t.Error("a brief said what its notes have")
	}
}
