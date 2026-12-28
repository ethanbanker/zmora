package hand

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"zmora/internal/core"
)

func (b *bench) guess(copy bool, asked, cmd string, write ...string) Status {
	b.t.Helper()
	in, _ := json.Marshal(ShellInput{Command: cmd})
	r := NewRequest("shell", core.ClassWork, nil, in)
	r.Task, r.Write, r.Copy, r.Land = "t_1", write, copy, copy
	r.Spare = &Spare{Asked: asked, Since: b.since}
	return b.send(r)
}

func TestAGuessDeletesNothing(t *testing.T) {
	for name, c := range map[string]struct {
		asked, cmd string
		kept       string // what the command would have deleted
		gone, here string
	}{
		"nobody said which":    {"The folder is d. Remove the files there that nobody uses any more.", "rm d/old.txt", "d/old.txt", "", "d/old.txt"},
		"all of the folder":    {"The folder is d. Remove what is unused.", "rm -rf d", "d/b.tmp d/old.txt d/sub/c.txt", "", "d/old.txt d/sub/c.txt"},
		"and made it again":    {"The folder is d. Tidy it.", "rm -rf d; mkdir d; echo x > d/new", "d/b.tmp d/old.txt d/sub/c.txt", "", "d/old.txt d/new"},
		"emptied":              {"Tidy d.", ": > d/old.txt", "d/old.txt", "", "d/old.txt"},
		"by name":              {"Delete old.txt in d.", "rm d/old.txt", "", "d/old.txt", "d/b.tmp"},
		"by path":              {"Delete d/old.txt", "rm d/old.txt", "", "d/old.txt", ""},
		"part of another name": {"Delete very-old.txt", "rm d/old.txt", "d/old.txt", "", "d/old.txt"},
		"by pattern":           {"Delete all *.tmp files", "rm d/*.tmp", "", "d/b.tmp", "d/old.txt"},
		"by ending":            {"Delete every .tmp file.", "rm -f d/*.t*", "d/old.txt", "d/b.tmp", "d/old.txt"},
		"any":                  {"Tidy up ** please *", "rm d/old.txt", "d/old.txt", "", "d/old.txt"},
		"a folder by name":     {"Delete the folder sub in d", "rm -r d/sub", "", "d/sub", "d/old.txt"},
		"moved":                {"Put the files of d in archive", "mkdir d/archive; mv d/old.txt d/archive/", "", "d/old.txt", "d/archive/old.txt"},
		"its own":              {"Make a list", "echo x > d/list; rm d/list; echo y > d/made", "", "d/list", "d/made"},
		"rewritten":            {"Fix it", "sed -i s/o/0/ d/old.txt", "", "", "d/old.txt"},
	} {
		for _, copy := range []bool{false, true} {
			t.Run(name+map[bool]string{true: " in its own copy"}[copy], func(t *testing.T) {
				b := newBench(t, nil)
				for _, f := range []string{"d/old.txt", "d/b.tmp", "d/sub/c.txt"} {
					b.put(f, "contents of "+f)
				}
				time.Sleep(20 * time.Millisecond)
				b.since = time.Now().UnixNano()
				// The folder itself is all it may write to, so no layer would be needed.
				st := b.guess(copy, c.asked, c.cmd, ".")
				slices.Sort(st.Kept)
				if st.State != Done || strings.Join(st.Kept, " ") != c.kept {
					t.Errorf("%s, kept %v, want %q; refused %q; %s %s", st.State, st.Kept, c.kept, st.Refused, st.Error, st.Output)
				}
				for _, f := range strings.Fields(c.gone) {
					if _, err := os.Lstat(b.work + "/" + f); err == nil {
						t.Errorf("%s is still there", f)
					}
				}
				for _, f := range strings.Fields(c.here) {
					if s := b.read(f); s == "MISSING" || s == "" {
						t.Errorf("%s: %q", f, s)
					}
				}
				if !strings.Contains(strings.Join(st.Refused, " "), "does not name") && c.kept != "" {
					t.Errorf("it is not told: %q", st.Refused)
				}
				if c.kept != "" {
					return
				}
				// What it made or changed is its own to delete, in a later command too.
				for _, f := range strings.Fields(c.here) {
					if f == "d/made" {
						if st := b.guess(copy, c.asked, "rm "+f, "."); len(st.Kept) != 0 {
							t.Errorf("it cannot delete its own file: %q", st.Kept)
						}
					}
				}
			})
		}
	}
}
