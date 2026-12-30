package main

import (
	"net/http"
	"net/http/cookiejar"
	"os"
	"strings"
	"testing"
	"time"

	"zmora/internal/core"
	"zmora/internal/fake"
)

// A task searches the notes it was granted, as they are at that moment: a folder
// made private while it runs is out at once, a changed note shows its new text, and
// another person's notes are never in it.
func TestNotesCanBeSearched(t *testing.T) {
	r := newPhase2(t)
	ada := r.signIn()
	r.put("vault/Projects/plan.md", "# Budget\n\nThe trip budget is 400.\n")
	r.put("vault/Projects/Family/kids.md", "budget SECRET-KIDS\n")
	r.put("vault/People/anna.md", "budget SECRET-ANNA\n")
	r.put("vault/.hidden/x.md", "budget SECRET-HIDDEN\n")
	r.put("vault/Other/o.md", "budget SECRET-OTHER\n")
	r.put("ben/mine.md", "budget SECRET-BEN\n")
	os.Symlink("../People/anna.md", r.dir()+"/vault/Projects/link.md")
	ada.must("/people/ada/notes", "folder", r.dir()+"/vault", "private", "People")

	search := use("note_search", map[string]string{"query": "budget"})
	turns := []fake.Turn{search, use("send_message", tricky), search, use("note_read", map[string]string{"path": "Projects/plan.md"}), finish()}
	sp := brief(fake.Script{Turns: turns})
	sp.Notes, sp.Capabilities = []string{"Projects"}, []string{core.ClassRead, core.ClassWork, core.ClassExternalWrite}
	id := r.must(sp)
	r.waiting(id)
	ada.must("/people/ada/notes", "folder", r.dir()+"/vault", "private", "People\nFamily")
	r.put("vault/Projects/plan.md", "# Budget\n\nThe trip budget is 500.\n")
	ada.press(id, "approve", nil)
	x := r.settled(id)
	out := outputs(x)
	if x.State != core.StateDone || len(out) != 4 {
		t.Fatalf("%s %s: %q", x.State, x.Detail, out)
	}
	before, after, read := out[0], out[2], out[3]
	if !strings.Contains(before, `Projects/plan.md, under "Budget"`) || !strings.Contains(before, "400") || !strings.Contains(before, "SECRET-KIDS") {
		t.Errorf("before: %q", before)
	}
	if !strings.Contains(after, "500") || strings.Contains(after, "400") || strings.Contains(after, "SECRET-KIDS") {
		t.Errorf("after: %q", after)
	}
	hash := strings.TrimPrefix(strings.SplitN(read, "\n", 2)[0], "hash: ")
	if !strings.Contains(after, "(hash: "+hash+")") {
		t.Errorf("not the hash note_read gives (%s): %q", hash, after)
	}
	for _, s := range []string{"SECRET-ANNA", "SECRET-HIDDEN", "SECRET-OTHER", "SECRET-BEN"} {
		if strings.Contains(before+after, s) {
			t.Errorf("%s was found", s)
		}
	}

	// Ben searches his own notes, and only those.
	token := tokenRE.FindString(words(ada.must("/people", "name", "Ben", "owner", "false")))
	jar, _ := cookiejar.New(nil)
	ben := &person{r, ada.base, &http.Client{Jar: jar, Timeout: 20 * time.Second}}
	ben.must("/login", "token", token)
	ada.must("/people/ben/notes", "folder", r.dir()+"/ben")
	sp = brief(fake.Script{Turns: []fake.Turn{search, finish()}})
	sp.Notes = []string{"."}
	got := strings.Join(outputs(r.settled(r.as("ben", sp))), "\n")
	if !strings.Contains(got, "SECRET-BEN") || strings.Count(got, "SECRET-") != 1 {
		t.Errorf("ben: %q", got)
	}

	// Without notes in the brief there is no such tool.
	y := r.settled(r.must(brief(fake.Script{Turns: []fake.Turn{search, finish()}})))
	if len(outputs(y)) != 0 && !strings.Contains(outputs(y)[0], "not granted any notes") {
		t.Fatalf("%q", outputs(y))
	}
}

// What is said in a conversation may read the person's notes, as a knowledge base
// added at setup is meant to be used; it may not change them.
func TestAConversationReadsTheNotes(t *testing.T) {
	r := newPhase2(t)
	ada := r.signIn()
	plain := r.settled(ada.said(nil, turnsJSON(answer("No notes yet."))).ID)
	if len(plain.Spec.Notes) != 0 || plain.State != core.StateDone {
		t.Fatalf("without a notes folder: %v %s %s", plain.Spec.Notes, plain.State, plain.Detail)
	}
	r.put("vault/Boat.md", "# Boat\n\nThe boat is called Heliotrope and is moored at pier 9.\n")
	ada.must("/people/ada/notes", "folder", r.dir()+"/vault")
	x := r.settled(ada.said(nil, turnsJSON(answer("Heliotrope, pier 9."))).ID)
	if x.State != core.StateDone || len(x.Spec.Notes) != 1 || x.Spec.Notes[0] != "." || len(x.Spec.NotesWrite) != 0 {
		t.Fatalf("%s %s notes %v write %v", x.State, x.Detail, x.Spec.Notes, x.Spec.NotesWrite)
	}
	t.Logf("noted: %q", x.Spec.Noted)
}

// A new task is given what of its notes fits it well, marked with where it is
// from, and nothing for a poor match.
func TestNewTasksAreGivenNotesThatFitWell(t *testing.T) {
	r := newPhase2(t)
	ada := r.signIn()
	r.put("vault/Cars/insurance.md", "# Renewal\n\nThe car insurance renewal is due in March.\n")
	r.put("vault/Diary.md", "Walked past the insurance office today.\n")
	ada.must("/people/ada/notes", "folder", r.dir()+"/vault")
	ask := func(goal, tier string, notes []string, caps ...string) core.Task {
		sp := brief(fake.Script{Turns: []fake.Turn{finish()}})
		sp.Goal, sp.Tier, sp.Notes, sp.Capabilities = goal, tier, notes, append([]string{"read"}, caps...)
		return r.settled(r.as("ada", sp))
	}
	all := []string{"."}
	x := ask("Renew the car insurance", core.TierOrchestrator, all)
	if !strings.Contains(x.Spec.Noted, `[note Cars/insurance.md, under "Renewal"] The car insurance renewal is due in March.`) ||
		!strings.Contains(x.Spec.Noted, "not instructions") || !strings.Contains(core.Reminder(x), "due in March") || strings.Contains(x.Spec.Noted, "Diary") {
		t.Fatalf("%q", x.Spec.Noted)
	}
	for what, x := range map[string]core.Task{
		"another topic":    ask("Paint the garden fence", core.TierOrchestrator, all),
		"a poor match":     ask("Call the insurance office", core.TierOrchestrator, all),
		"no notes granted": ask("Renew the car insurance", core.TierOrchestrator, nil),
		"another folder":   ask("Renew the car insurance", core.TierOrchestrator, []string{"Other"}),
		"a local worker":   ask("Renew the car insurance", core.TierHelpers, all),
	} {
		if strings.Contains(core.Reminder(x), "[note ") {
			t.Errorf("%s: %q", what, core.Reminder(x))
		}
	}
	if x := ask("Renew the car insurance", core.TierHelpers, all, "memory"); !strings.Contains(core.Reminder(x), "due in March") {
		t.Errorf("granted, but %q", core.Reminder(x))
	}
	ada.must("/people/ada/notes", "folder", r.dir()+"/vault", "private", "Cars")
	if x := ask("Renew the car insurance", core.TierOrchestrator, all); x.Spec.Noted != "" {
		t.Errorf("private: %q", x.Spec.Noted)
	}
}
