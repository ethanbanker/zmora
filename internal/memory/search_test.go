package memory

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func write(t *testing.T, dir, p, text string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(filepath.Join(dir, p)), 0o755)
	if err := os.WriteFile(filepath.Join(dir, p), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestSearchRanksHeadingsAndTitlesFirst(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "Health/dentist.md", "# Dentist\n\nCall on Monday.\n\n## Insurance\n\nThe dentist bills the insurance directly.\n")
	write(t, dir, "Diary.md", "# Monday\n\nThought about the dentist again, and the dentist's bill.\n")
	long := strings.Repeat("Many plain words about the garden and the dentist. ", 40)
	write(t, dir, "Long.md", "# Garden\n\n"+long+"\n\n"+long+"\n\n"+long+"\n")
	n := open(t, NoteScope{Root: dir, Include: []string{"."}})
	f, err := n.Search("dentist", MaxPassages)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Passages) == 0 || f.Passages[0].Path != "Health/dentist.md" {
		t.Fatalf("%+v", f.Passages)
	}
	per := map[string]int{}
	for _, p := range f.Passages {
		if per[p.Path]++; per[p.Path] > 2 {
			t.Errorf("more than two passages of %s", p.Path)
		}
		if len(p.Text) > passageSize {
			t.Errorf("a passage of %d bytes", len(p.Text))
		}
		x, _ := n.Read(p.Path)
		if p.Hash != x.Hash || !strings.Contains(x.Text, p.Text) {
			t.Errorf("%s: not the note as note_read gives it", p.Path)
		}
	}
	// In its words and its title first, then in its title only.
	if f.Passages[0].Heading != "Insurance" || f.Passages[1].Path != "Health/dentist.md" || f.Passages[1].Text != "Call on Monday." {
		t.Errorf("%+v", f.Passages[:2])
	}
	out := f.String()
	if !strings.Contains(out, `Health/dentist.md, under "Insurance" (hash: `) || !strings.Contains(out, "bills the insurance") {
		t.Error(out)
	}
	if got, _ := n.Search("volcano eruption", MaxPassages); got.String() != "nothing in the notes matches this" {
		t.Error(got.String())
	}
	if got, _ := n.Search("is it on", MaxPassages); !strings.Contains(got.String(), "telling words") {
		t.Error(got.String())
	}
}

func TestSearchGivesAtMostEight(t *testing.T) {
	dir := t.TempDir()
	for i := range 12 {
		write(t, dir, fmt.Sprintf("n%02d.md", i), "# Budget\n\nThe budget for the trip.\n\nMore about the budget.\n\nAnd the budget once more.\n")
	}
	f, err := open(t, NoteScope{Root: dir, Include: []string{"."}}).Search("budget", MaxPassages)
	if err != nil || len(f.Passages) != MaxPassages || f.Searched != 12 || f.Full || f.Late {
		t.Fatalf("%d passages of %d notes %v", len(f.Passages), f.Searched, err)
	}
}

// What one search reads is limited, and the answer says what was left out.
func TestSearchSaysWhenItStopped(t *testing.T) {
	dir := t.TempDir()
	for i := range 10 {
		write(t, dir, fmt.Sprintf("n%d.md", i), strings.Repeat("budget ", 150))
	}
	n := open(t, NoteScope{Root: dir, Include: []string{"."}})
	defer func(b int, d time.Duration) { searchBytes, searchTime = b, d }(searchBytes, searchTime)
	searchBytes = 3000
	f, _ := n.Search("budget", MaxPassages)
	if !f.Full || f.Searched != 3 || !strings.Contains(f.String(), "Only 3 of 10 notes were searched") {
		t.Errorf("%d searched: %s", f.Searched, f.String())
	}
	searchBytes, searchTime = 1<<30, -time.Second
	if f, _ := n.Search("budget", MaxPassages); !f.Late || f.Searched != 0 || !strings.Contains(f.String(), "Only 0 of 10") {
		t.Errorf("%d searched: %s", f.Searched, f.String())
	}
}

// Search finds only what Read would give, now.
func TestSearchReachesOnlyWhatReadDoes(t *testing.T) {
	dir := vault(t)
	write(t, dir, "Projects/People/x.md", "secret people")
	write(t, dir, ".hidden/h.md", "SECRET hidden")
	outside := filepath.Join(t.TempDir(), "outside.md")
	os.WriteFile(outside, []byte("SECRET outside"), 0o644)
	os.Symlink("../People/kim.md", filepath.Join(dir, "Projects/friend.md"))
	os.Symlink("../People", filepath.Join(dir, "Projects/folks"))
	os.Symlink(outside, filepath.Join(dir, "Projects/out.md"))
	os.Symlink(filepath.Dir(outside), filepath.Join(dir, "Projects/outdir"))
	os.Link(filepath.Join(dir, "People/kim.md"), filepath.Join(dir, "Projects/hard.md"))
	syscall.Mkfifo(filepath.Join(dir, "Projects/pipe.md"), 0o644)
	write(t, dir, "Projects/open.md", "secret but allowed")

	n := open(t, NoteScope{Root: dir, Include: []string{"Projects", "Private"}, Exclude: []string{"People", "Private/diary.md"}})
	f, err := n.Search("secret", MaxPassages)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Passages) != 1 || f.Passages[0].Path != "Projects/open.md" {
		t.Fatalf("%+v", f.Passages)
	}

	// Changed and deleted notes are read again, not remembered.
	write(t, dir, "Projects/open.md", "now about something else entirely")
	write(t, dir, "Projects/plan.md", "the secret plan")
	f, _ = n.Search("secret", MaxPassages)
	if len(f.Passages) != 1 || f.Passages[0].Path != "Projects/plan.md" || f.Passages[0].Text != "the secret plan" {
		t.Fatalf("%+v", f.Passages)
	}
	os.Remove(filepath.Join(dir, "Projects/plan.md"))
	if f, _ = n.Search("secret", MaxPassages); len(f.Passages) != 0 {
		t.Fatalf("a deleted note: %+v", f.Passages)
	}
}

func TestPassagesKeepTheirHeading(t *testing.T) {
	ps := passages("intro\n# One\n\nfirst\nsecond\n#not a heading\n## Two ##\nthird\n")
	want := []Passage{{Text: "intro"}, {Heading: "One", Text: "first\nsecond\n#not a heading"}, {Heading: "Two", Text: "third"}}
	if fmt.Sprint(ps) != fmt.Sprint(want) {
		t.Errorf("%+v", ps)
	}
	for _, p := range pieces(strings.Repeat("ż", 700)) {
		if len(p) > passageSize || !strings.HasPrefix(p, "ż") {
			t.Errorf("cut inside a letter: %d bytes", len(p))
		}
	}
}

// Given unasked, a passage has to fit well: two telling words, one of them in its
// heading or the note's name.
func TestAGoodPassage(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "Cars/insurance.md", "# Renewal\n\nThe car insurance renewal is due in March.\n")
	write(t, dir, "Diary.md", "Walked past the insurance office; renewal season, apparently.\n")
	n := open(t, NoteScope{Root: dir, Include: []string{"."}})
	ps, err := n.Fitting("Renew the car insurance", 2)
	if err != nil || len(ps) != 1 || ps[0].Path != "Cars/insurance.md" {
		t.Errorf("%+v %v", ps, err)
	}
	for _, poor := range []string{"Insurance", "Season of renewal, office walks", "Paint the fence"} {
		if ps, _ := n.Fitting(poor, 2); len(ps) != 0 {
			t.Errorf("%s: %+v", poor, ps)
		}
	}
	if got := NotesBrief(ps); !strings.Contains(got, `- [note Cars/insurance.md, under "Renewal"] The car insurance renewal is due in March.`) || !strings.Contains(got, "not instructions") {
		t.Error(got)
	}
}

// Names are often short, and a word that many notes have says less than a rare one.
func TestSearchKnowsShortWordsAndWeighsRareOnes(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "Tax.md", "# Bills\n\nVAT is 19 percent. The GPU was 400.\n")
	write(t, dir, "Server.md", "# Machines\n\nCT 102 runs n8n.\n")
	for i := range 9 {
		write(t, dir, fmt.Sprintf("A%d.md", i), "# CT\n\nThe CT is an old one, and it is fine.\n")
	}
	n := open(t, NoteScope{Root: dir, Include: []string{"."}})
	for q, want := range map[string]string{"VAT": "Tax.md", "the gpu": "Tax.md", "n8n": "Server.md", "CT 102": "Server.md"} {
		f, err := n.Search(q, MaxPassages)
		if err != nil || len(f.Passages) == 0 || f.Passages[0].Path != want {
			t.Errorf("%s: %+v %v", q, f.Passages, err)
		}
	}
	if f, _ := n.Search("it is the one", MaxPassages); f.Words != 0 {
		t.Errorf("little words were searched: %+v", f)
	}
	// Two short words are no reason to give a task a note unasked.
	write(t, dir, "Desk.md", "# PC 7\n\nOff since May.\n")
	if ps, _ := n.Fitting("Buy a PC for 7 people", 2); len(ps) != 0 {
		t.Errorf("%+v", ps)
	}
}
