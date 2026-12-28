package memory

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
)

func vault(t *testing.T) string {
	dir := t.TempDir()
	for p, s := range map[string]string{
		"Projects/plan.md": "plan", "Projects/sub/deep.md": "deep", "Projects/People/x.md": "SECRET", "People/kim.md": "SECRET",
		"Private/diary.md": "SECRET", "Other/o.md": "other", ".trash/kim.md": "SECRET", "Projects/data.txt": "text", "Changelog.md": "# Log",
	} {
		os.MkdirAll(filepath.Dir(filepath.Join(dir, p)), 0o755)
		if err := os.WriteFile(filepath.Join(dir, p), []byte(s), 0o640); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func open(t *testing.T, sc NoteScope) *Notes {
	t.Helper()
	n, err := OpenNotes(sc)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { n.Close() })
	return n
}

func TestNotesEscapes(t *testing.T) {
	dir := vault(t)
	outside := filepath.Join(t.TempDir(), "outside.md")
	os.WriteFile(outside, []byte("SECRET"), 0o644)
	link := func(to, at string) {
		if err := os.Symlink(to, filepath.Join(dir, at)); err != nil {
			t.Fatal(err)
		}
	}
	link("../People/kim.md", "Projects/friend.md")
	link("../People", "Projects/folks")
	link(outside, "Projects/out.md")
	link(filepath.Dir(outside), "Projects/outdir")
	link("plan.md", "Projects/alias.md")
	if err := os.Link(filepath.Join(dir, "People/kim.md"), filepath.Join(dir, "Projects/hard.md")); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(dir, "Projects/pipe.md"), 0o644); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "Projects/e\u0301.md"), []byte("SECRET"), 0o644) // decomposed spelling

	n := open(t, NoteScope{Root: dir, Include: []string{"."}, Exclude: []string{"People", "Private/diary.md", ".obsidian"}})
	for _, p := range []string{
		"People/kim.md", "people/kim.md", "PEOPLE/KIM.md", "Peop\u017fle/kim.md", "Projects/People/x.md", "Projects/../People/kim.md", "./People/kim.md",
		"People//kim.md", "/People/kim.md", filepath.Join(dir, "People/kim.md"), "People/./kim.md", "People /kim.md", "People./kim.md", `People\kim.md`,
		`Projects\..\People\kim.md`, "Peo\u200bple/kim.md", "People\x00/kim.md", "People/kim.md\x00.md", "PEOPLE~1/kim.md", "People/kim.md::$DATA", "%50eople/kim.md",
		"Private/diary.md", "private/DIARY.md", ".trash/kim.md", "Projects/friend.md", "Projects/folks/kim.md", "Projects/out.md", "Projects/outdir/outside.md",
		"Projects/alias.md", "Projects/hard.md", "Projects/pipe.md", "Projects/e\u0301.md", "Projects/data.txt", "Projects", "../" + filepath.Base(dir) + "/People/kim.md", "", ".", "..",
	} {
		if got, err := n.Read(p); err == nil {
			t.Errorf("read %q: %q", p, got.Text)
		}
	}
	names, err := n.List()
	if err != nil || !slices.Equal(names, []string{"Changelog.md", "Other/o.md", "Projects/plan.md", "Projects/sub/deep.md"}) {
		t.Errorf("%q %v", names, err)
	}
	for _, p := range names {
		if got, err := n.Read(p); err != nil || strings.Contains(got.Text, "SECRET") {
			t.Error(p, got, err)
		}
	}
}

// An excluded folder can also be a link, so its real place has to be out of reach.
func TestNotesExcludedLinkCoversItsTarget(t *testing.T) {
	dir := vault(t)
	os.Symlink("Private", filepath.Join(dir, "Family"))
	n := open(t, NoteScope{Root: dir, Include: []string{"."}, Exclude: []string{"Family"}})
	if _, err := n.Read("Private/diary.md"); err == nil {
		t.Error("read the target of an excluded link")
	}
}

// Excluded folders must not even be opened: here opening one would fail loudly.
func TestNotesNeverOpenExcluded(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root can open anything")
	}
	dir := vault(t)
	for _, p := range []string{"People", "Projects/People"} {
		os.Chmod(filepath.Join(dir, p), 0)
		defer os.Chmod(filepath.Join(dir, p), 0o755)
	}
	if _, err := open(t, NoteScope{Root: dir, Include: []string{"."}, Exclude: []string{"people"}}).List(); err != nil {
		t.Error(err)
	}
	if _, err := open(t, NoteScope{Root: dir, Include: []string{"."}}).List(); err == nil {
		t.Error("this test proves nothing: the folder can be opened")
	}
}

func TestNotesIncludeIsRequired(t *testing.T) {
	dir := vault(t)
	n := open(t, NoteScope{Root: dir})
	if names, _ := n.List(); len(names) != 0 {
		t.Error(names)
	}
	n = open(t, NoteScope{Root: dir, Include: []string{"Projects/sub"}})
	if names, _ := n.List(); !slices.Equal(names, []string{"Projects/sub/deep.md"}) {
		t.Error(names)
	}
	if _, err := n.Read("Projects/plan.md"); !errors.Is(err, ErrOutside) {
		t.Error(err)
	}
	for _, x := range []string{"../People", "People/../People", `a\b`, "", "Peo\u200bple"} {
		if _, err := OpenNotes(NoteScope{Root: dir, Include: []string{"."}, Exclude: []string{x}}); err == nil {
			t.Errorf("exclude %q would protect nothing and was accepted", x)
		}
	}
	if _, err := OpenNotes(NoteScope{Root: dir, Include: []string{"."}, Write: []string{"Projects"}}); err == nil {
		t.Error("writing without a changelog")
	}
}

func TestNotesWrite(t *testing.T) {
	dir := vault(t)
	g := Grant{Profile: "p1"}
	n := open(t, NoteScope{Root: dir, Include: []string{"."}, Exclude: []string{"People"}, Write: []string{"Projects", "People"}, Changelog: "Changelog.md"})
	note, _ := n.Read("Projects/plan.md")
	ev, err := n.Write(g, note.Path, "plan B", note.Hash, "task t_1", "new\n- forged line", t0)
	if err != nil {
		t.Fatal(err)
	}
	var p NoteWritten
	json.Unmarshal(ev.Payload, &p)
	after, _ := n.Read(note.Path)
	if ev.Profile != "p1" || p.Before != note.Hash || p.After != after.Hash || after.Text != "plan B" {
		t.Errorf("%+v %+v", p, after)
	}
	if fi, _ := os.Stat(filepath.Join(dir, note.Path)); fi.Mode().Perm() != 0o640 {
		t.Error("the note's permissions changed", fi.Mode())
	}
	if log, _ := os.ReadFile(filepath.Join(dir, "Changelog.md")); string(log) != "# Log\n- 2030-01-01 09:00 Projects/plan.md: new - forged line (task t_1)" {
		t.Errorf("%q", log)
	}
	if _, err := n.Write(g, note.Path, "plan C", note.Hash, "t", "stale", t0); !errors.Is(err, ErrChanged) {
		t.Error("a stale write went through", err)
	}
	if _, err := n.Write(g, note.Path, "plan C", "", "t", "as new", t0); !errors.Is(err, ErrChanged) {
		t.Error("an existing note was created over", err)
	}
	if _, err := n.Write(g, "Projects/new.md", "x", "", "t", "add", t0); err != nil {
		t.Error(err)
	}
	for name, path := range map[string]string{"outside": "Other/o.md", "excluded": "People/kim.md", "excluded inside": "Projects/people/x.md", "case twin": "Projects/PLAN.md",
		"changelog": "Changelog.md", "changelog by case": "changelog.md", "no folder": "Projects/none/x.md", "escape": "Projects/../Other/o.md"} {
		seen := ""
		if b, err := os.ReadFile(filepath.Join(dir, path)); err == nil {
			seen = hashText(string(b))
		}
		if _, err := n.Write(g, path, "x", seen, "t", "w", t0); err == nil {
			t.Errorf("%s: wrote %s", name, path)
		}
	}
	if _, err := n.Write(Grant{}, "Projects/n.md", "x", "", "t", "w", t0); err == nil {
		t.Error("wrote without a profile")
	}
	left, _ := filepath.Glob(filepath.Join(dir, "Projects/.zmora-*"))
	if len(left) > 0 {
		t.Error("left behind", left)
	}
	if o, _ := os.ReadFile(filepath.Join(dir, "Other/o.md")); string(o) != "other" {
		t.Error("another note changed")
	}
}

func TestNotesConcurrentWritersLoseNothing(t *testing.T) {
	dir := vault(t)
	n := open(t, NoteScope{Root: dir, Include: []string{"."}, Write: []string{"Projects"}, Changelog: "Changelog.md"})
	note, _ := n.Read("Projects/plan.md")
	var wg sync.WaitGroup
	var mu sync.Mutex
	won := 0
	for range 8 {
		wg.Go(func() {
			if _, err := n.Write(Grant{Profile: "p1"}, note.Path, "mine", note.Hash, "t", "w", t0); err == nil {
				mu.Lock()
				won++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if won != 1 {
		t.Errorf("%d writers replaced the same version", won)
	}
}
