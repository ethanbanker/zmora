package hand

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"zmora/internal/core"
)

func (b *bench) own(task, cmd string, land bool, write ...string) Status {
	b.t.Helper()
	in, _ := json.Marshal(ShellInput{Command: cmd})
	r := NewRequest("shell", core.ClassWork, nil, in)
	r.Task, r.Write, r.Copy, r.Land = task, write, true, land
	return b.send(r)
}

func TestOwnCopyStaysPrivateUntilItPasses(t *testing.T) {
	b := newBench(t, nil)
	b.put("a/x", "1\n")
	b.put("a/gone", "g")
	b.put("a/old/f", "f")
	b.put("top", "top")
	st := b.own("t_1", "echo 2 >> a/x; mkdir -p a/n/m; echo new > a/n/m/f; rm a/gone; rm -r a/old; mkdir a/old; echo z > a/old/z; echo bad > top; echo s > stray", false, "a")
	if st.State != Done || strings.Join(st.Refused, "|") != "write stray, which is outside this task's scope|write top, which is outside this task's scope" {
		t.Fatalf("%+v", st)
	}
	if b.read("a/x") != "1\n" || b.read("a/gone") != "g" || b.read("a/old/f") != "f" || b.read("a/n/m/f") != "MISSING" {
		t.Fatal("the workspace changed before the task was done")
	}
	if st := b.own("t_1", "cat a/x top; ls a/old stray; test ! -e a/gone", false, "a"); !strings.HasPrefix(st.Output, "1\n2\ntop") || !strings.Contains(st.Output, "z\n") || st.ExitCode != 0 {
		t.Fatalf("the copy did not last, or kept what is out of scope: %+v", st)
	}
	if st := b.own("t_2", "cat a/x", false, "a"); st.Output != "1\n" {
		t.Fatalf("another task sees it: %+v", st)
	}
	if st := b.own("t_1", "false", true, "a"); st.State != FailedS || b.read("a/x") != "1\n" {
		t.Fatalf("a failed check let it through: %+v", st)
	}
	st = b.own("t_1", "grep -q 2 a/x", true, "a")
	if st.State != Done || !strings.Contains(st.Output, "Now in the workspace: a/gone, a/n/m/f, a/old, a/x") {
		t.Fatalf("%+v", st)
	}
	if b.read("a/x") != "1\n2\n" || b.read("a/gone") != "MISSING" || b.read("a/old/f") != "MISSING" || b.read("a/old/z") != "z\n" || b.read("a/n/m/f") != "new\n" || b.read("top") != "top" {
		t.Fatal("not all of it arrived")
	}
	if left, _ := filepath.Glob(b.state + "/copies/t_1"); len(left) != 0 {
		t.Fatal("the copy was left behind")
	}
}

func TestTwoCopiesOfOneFile(t *testing.T) {
	b := newBench(t, nil)
	b.put("f", "base\n")
	b.put("g", "g\n")
	b.own("t_1", "echo one >> f", false, ".")
	b.own("t_2", "echo two >> f; rm g", false, ".")
	if st := b.own("t_1", "true", true, "."); st.State != Done {
		t.Fatalf("%+v", st)
	}
	st := b.own("t_2", "true", true, ".")
	if st.State != FailedS || !strings.Contains(st.Output, "f, yours:\ntwo\nf, theirs:\none\n") || b.read("f") != "base\none\n" || b.read("g") != "g\n" {
		t.Fatalf("one overwrote the other, or half of it was kept: %+v", st)
	}
	if st := b.own("t_2", "cat /tmp/theirs/f", false, "."); st.Output != "base\none\n" {
		t.Fatalf("their version is not where the task was told: %+v", st)
	}
	if st := b.own("t_2", "true", true, "."); st.State != FailedS || b.read("f") != "base\none\n" {
		t.Fatalf("finishing again without looking was enough: %+v", st)
	}
	st = b.own("t_2", "cat /tmp/theirs/f > f; echo two >> f", true, ".")
	if st.State != Done || b.read("f") != "base\none\ntwo\n" || b.read("g") != "MISSING" {
		t.Fatalf("%+v %q", st, b.read("f"))
	}
}

func TestClashesOfOtherKinds(t *testing.T) {
	for name, c := range map[string]struct {
		mine  string
		their func(*bench)
		clash bool
	}{
		"both the same":              {"echo x > a", func(b *bench) { b.put("a", "x\n") }, false},
		"they removed it":            {"echo x > a", func(b *bench) { os.Remove(b.work + "/a") }, true},
		"both removed it":            {"rm a", func(b *bench) { os.Remove(b.work + "/a") }, false},
		"I removed and they changed": {"rm a", func(b *bench) { b.put("a", "theirs") }, true},
		"new under a removed dir":    {"rm -r d", func(b *bench) { b.put("d/new", "theirs") }, true},
		"both made it":               {"echo mine > new", func(b *bench) { b.put("new", "theirs") }, true},
		"something else":             {"echo x > a", func(b *bench) { b.put("d/f", "theirs") }, false},
		"a link of mine":             {"rm a; ln -s /etc/passwd a", func(b *bench) { b.put("a", "theirs") }, true},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t, nil)
			b.put("a", "a\n")
			b.put("d/f", "f\n")
			b.own("t_1", c.mine, false, ".")
			c.their(b)
			if st := b.own("t_1", "true", true, "."); (st.State == FailedS) != c.clash {
				t.Fatalf("%+v", st)
			}
		})
	}
}

func TestAnOldCopyIsNotSilentlyEmpty(t *testing.T) {
	b := newBench(t, nil)
	b.own("t_1", "echo x > a", false, ".")
	old := time.Now().Add(-keepCopy - time.Hour)
	os.Chtimes(b.state+"/copies/t_1", old, old)
	(&Server{state: b.state}).sweepCopies()
	if st := b.own("t_1", "true", true, "."); st.State != FailedS || !strings.Contains(st.Error, "was cleared after 30 days") {
		t.Fatalf("%+v", st)
	}
}

func TestLandingNeedsACopy(t *testing.T) {
	b := newBench(t, nil)
	in, _ := json.Marshal(ShellInput{Command: "true"})
	r := NewRequest("shell", core.ClassWork, nil, in)
	r.Land = true
	if st := b.send(r); st.State != FailedS || !strings.Contains(st.Error, "nothing was run") {
		t.Fatalf("%+v", st)
	}
}

const book = "# Book\n\n## A\n\nTBD\n\n## B\n\nTBD\n\n## C\n\nTBD\n"

func TestEditsInDifferentPlacesAreMerged(t *testing.T) {
	b := newBench(t, nil)
	b.put("f", book)
	fill := func(sec, text string) string { return "sed -i '/^## " + sec + "$/,/TBD/s/TBD/" + text + "/' f" }
	b.own("t_a", fill("A", "one"), false, ".")
	b.own("t_b", fill("B", "two"), false, ".")
	// t_c read the file, and writes all of it from memory after others changed it.
	b.own("t_c", "cat f", false, ".")
	if st := b.own("t_a", "grep -q one f", true, "."); st.State != Done {
		t.Fatalf("%+v", st)
	}
	st := b.own("t_b", "grep -q one f && grep -q two f", true, ".") // the check sees both
	if st.State != Done || !strings.Contains(st.Output, "Their edits are now in your copy too: f") {
		t.Fatalf("%+v", st)
	}
	stale := strings.Replace(book, "## C\n\nTBD", "## C\n\nthree", 1)
	b.own("t_c", "cat > f <<'E'\n"+stale+"E", false, ".")
	if st := b.own("t_c", "grep -q three f", true, "."); st.State != Done {
		t.Fatalf("%+v", st)
	}
	if want := "# Book\n\n## A\n\none\n\n## B\n\ntwo\n\n## C\n\nthree\n"; b.read("f") != want {
		t.Fatalf("%q", b.read("f"))
	}
}

// Their edits were merged in, the check failed, and the task writes the whole file
// again from what it read at the start. That must not take their edits out.
func TestARewriteFromMemoryKeepsWhatWasMergedIn(t *testing.T) {
	b := newBench(t, nil)
	b.put("f", book)
	b.own("t_c", "cat f; sed -i '/^## C$/,/TBD/s/TBD/oops/' f", false, ".")
	for sec, text := range map[string]string{"A": "one", "B": "two"} {
		b.own("t_"+text, "sed -i '/^## "+sec+"$/,/TBD/s/TBD/"+text+"/' f", false, ".")
		if st := b.own("t_"+text, "grep -q "+text+" f", true, "."); st.State != Done {
			t.Fatalf("%+v", st)
		}
		if st := b.own("t_c", "grep -q three f", true, "."); st.State != FailedS || !strings.Contains(st.Output, "in your copy too: f") {
			t.Fatalf("%+v", st)
		}
	}
	b.own("t_c", "cat > f <<'E'\n"+strings.Replace(book, "## C\n\nTBD", "## C\n\nthree", 1)+"E", false, ".")
	if st := b.own("t_c", "grep -q three f", true, "."); st.State != Done {
		t.Fatalf("%+v", st)
	}
	if want := "# Book\n\n## A\n\none\n\n## B\n\ntwo\n\n## C\n\nthree\n"; b.read("f") != want {
		t.Fatalf("%q", b.read("f"))
	}
}

// The same where both changed neighbouring lines: writing the old line again is not
// an answer, writing another one is.
func TestAnOldLineDoesNotSettleAClash(t *testing.T) {
	b := newBench(t, nil)
	b.put("f", "top\nx\ny\nend\n")
	b.own("t_1", "sed -i s/x/X/ f", false, ".")
	b.own("t_2", "sed -i s/y/Y/ f", false, ".")
	b.own("t_1", "true", true, ".")
	if st := b.own("t_2", "true", true, "."); st.State != FailedS || !strings.Contains(st.Output, "both of you changed the same lines") {
		t.Fatalf("%+v", st)
	}
	b.own("t_2", "printf 'top\nx\nY\nend\n' > f", false, ".")
	if st := b.own("t_2", "true", true, "."); st.State != FailedS || b.read("f") != "top\nX\ny\nend\n" {
		t.Fatalf("their line was undone: %+v %q", st, b.read("f"))
	}
	b.own("t_2", "printf 'top\nXX\nY\nend\n' > f", false, ".")
	if st := b.own("t_2", "true", true, "."); st.State != Done || b.read("f") != "top\nXX\nY\nend\n" {
		t.Fatalf("%+v %q", st, b.read("f"))
	}
}

func TestAMergeThatFailsTheCheckIsNotKept(t *testing.T) {
	b := newBench(t, nil)
	b.put("f", book)
	b.own("t_a", "sed -i 's/# Book/# Tome/' f", false, ".")
	b.own("t_b", "echo end >> f", false, ".")
	b.own("t_a", "true", true, ".")
	now := b.read("f")
	if st := b.own("t_b", "grep -q '# Book' f", true, "."); st.State != FailedS || !strings.Contains(st.Output, "Others changed") || b.read("f") != now {
		t.Fatalf("%+v", st)
	}
}

// Somebody outside the harness changed a file between two calls of a task, so what
// it read before is not known.
func TestAChangeFromOutsideIsShown(t *testing.T) {
	b := newBench(t, nil)
	b.put("f", book)
	b.own("t_a", "cat f", false, ".")
	b.put("f", book+"by hand\n")
	b.own("t_a", "printf 'all new\n' > f", false, ".")
	if st := b.own("t_a", "true", true, "."); st.State != FailedS || !strings.Contains(st.Output, "- f: their version is /tmp/theirs/f") || b.read("f") != book+"by hand\n" {
		t.Fatalf("%+v", st)
	}
}

func TestChecksOfOneFileWaitForEachOther(t *testing.T) {
	b := newBench(t, nil)
	b.put("f", strings.Repeat("line\n\n", 40))
	done := make(chan Status, 8)
	for i := range 8 {
		b.own("t_"+string(rune('a'+i)), fmt.Sprintf("sed -i '%ds/line/%d/' f", 1+i*8, i), false, ".")
	}
	for i := range 8 {
		go func() { done <- b.own("t_"+string(rune('a'+i)), fmt.Sprintf("sleep 0.1; grep -qx %d f", i), true, ".") }()
	}
	for range 8 {
		if st := <-done; st.State != Done {
			t.Errorf("%+v", st)
		}
	}
	for i := range 8 {
		if !strings.Contains(b.read("f"), fmt.Sprintf("%d\n", i)) {
			t.Errorf("the edit of task %d is lost: %q", i, b.read("f"))
		}
	}
}

func TestMerge3(t *testing.T) {
	for _, c := range []struct {
		base, mine, theirs, want string
		both                     int
	}{
		{"a\nb\nc\n", "A\nb\nc\n", "a\nb\nC\n", "A\nb\nC\n", 0},
		{"a\nb\nc\n", "a\nX\nc\n", "a\nY\nc\n", "a\nX\nc\n", 1},
		{"a\nb\nc\n", "a\nX\nc\n", "a\nX\nc\nd\n", "a\nX\nc\nd\n", 0},
		{"a\nb\nc\n", "a\nc\n", "a\nb\nc\nd\n", "a\nc\nd\n", 0},
		{"a\nb\nc\n", "a\nc\n", "a\nB\nc\n", "a\nc\n", 1},
		{"", "x\n", "", "x\n", 0},
		{"", "x\n", "y\n", "x\n", 1},
		{"a", "a\n", "a", "a\n", 0},
		{"a\nb", "a\nb\nc", "0\na\nb", "0\na\nb\nc", 0},
		{"a\nb\n", "", "a\nb\n", "", 0},
		{"\n\n\n", "\nx\n\n\n", "\n\n\ny\n", "\nx\n\n\ny\n", 0},
	} {
		got, both := merge3([]byte(c.base), []byte(c.mine), []byte(c.theirs))
		if got != c.want || len(both) != c.both {
			t.Errorf("%q + %q + %q: %q, %d places", c.base, c.mine, c.theirs, got, len(both))
		}
	}
}

// Whatever the edits, a line only one side added is in the result or reported.
func FuzzMerge3(f *testing.F) {
	f.Add("a\nb\nc\n", "a\nc\n", "a\nb\nd\n")
	f.Add("a\n\na\n", "\na\nq\n", "a\nz\n\na")
	f.Fuzz(func(t *testing.T, base, mine, theirs string) {
		got, both := merge3([]byte(base), []byte(mine), []byte(theirs))
		all := got
		for _, o := range both {
			all += o.theirs
		}
		for _, side := range []string{mine, theirs} {
			for _, l := range lines([]byte(side)) {
				if !slices.Contains(lines([]byte(base)), l) && !strings.Contains(all, l) {
					t.Fatalf("lost %q: %q", l, got)
				}
			}
		}
		if len(both) == 0 {
			if again, more := merge3([]byte(theirs), []byte(got), []byte(theirs)); again != got || len(more) > 0 {
				t.Fatalf("twice is not the same: %q %q", got, again)
			}
		}
		if same, _ := merge3([]byte(base), []byte(base), []byte(theirs)); same != theirs {
			t.Fatalf("%q", same)
		}
	})
}
