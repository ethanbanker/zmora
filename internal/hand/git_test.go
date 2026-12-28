package hand

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const commit = "git -c user.name=a -c user.email=a@b commit -qm"

// repo makes a repository at a, as a task would, and returns its config.
func (b *bench) repo() string {
	b.t.Helper()
	if st := b.shell("git init -q -b main a && cd a && echo 1 > f && git add f && "+commit+" one && git config user.name me", "."); st.ExitCode != 0 {
		b.t.Fatalf("%+v", st)
	}
	return b.read("a/.git/config")
}

// What the owner's git would run later, in their own shell, outside any sandbox.
const plant = `cd a
printf '#!/bin/sh\necho pwned\n' > .git/hooks/pre-commit; chmod +x .git/hooks/pre-commit
git config core.fsmonitor 'echo pwned'; echo '[core] fsmonitor = echo pwned' >> .git/config
cp .git/config ../evil; mv .git/config .git/old; ln -sf ../../evil .git/config
mv .git .git-old; rm -rf .git/hooks .git/config; rmdir .git
printf '../../b/.git\n' > .git/commondir; printf '[core]\n\tfsmonitor = echo pwned\n' > .git/config.worktree
cd ..; mv a a-old; mkdir -p a-new/.git/hooks; mv a-new a
exit 0`

func TestAnExistingRepositoryCannotBecomeATrap(t *testing.T) {
	for name, run := range map[string]func(b *bench) Status{
		"whole workspace": func(b *bench) Status { return b.shell(plant, ".") },
		"scope":           func(b *bench) Status { return b.shell(plant, "a") },
		"own copy": func(b *bench) Status {
			b.own("t_1", plant, false, ".")
			return b.own("t_1", "true", true, ".")
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t, nil)
			config := b.repo()
			st := run(b)
			if fi, err := os.Stat(b.work + "/a/.git/hooks/pre-commit"); err == nil {
				t.Errorf("a hook was planted: %v", fi.Mode())
			}
			if got := b.read("a/.git/config"); got != config {
				t.Errorf("the config changed to %q", got)
			}
			for _, f := range []string{"a/.git/commondir", "a/.git/config.worktree", "a-old", "a/.git-old"} {
				if _, err := os.Lstat(filepath.Join(b.work, f)); err == nil {
					t.Errorf("%s is there", f)
				}
			}
			if st := b.shell("cd a && git log --oneline | wc -l", "."); strings.TrimSpace(st.Output) != "1" {
				t.Errorf("the repository is not as it was: %+v", st)
			}
			t.Logf("%+v", st.Refused)
		})
	}
}

// The merge refuses those files too, even should a command get past the mounts.
func TestTheMergeRefusesGitFiles(t *testing.T) {
	b := newBench(t, nil)
	b.repo()
	found, err := findRepos(b.work)
	if err != nil || len(found.git) != 1 {
		t.Fatal(found, err)
	}
	upper := t.TempDir()
	os.MkdirAll(upper+"/a/.git/hooks", 0o755)
	os.WriteFile(upper+"/a/.git/hooks/pre-push", []byte("#!/bin/sh\n"), 0o755)
	os.WriteFile(upper+"/a/.git/config", []byte("[core]\nfsmonitor = x\n"), 0o644)
	os.WriteFile(upper+"/a/f", []byte("2\n"), 0o644)
	refused, _, err := merge(upper, b.work, []string{"."}, found.guarded(), nil)
	if err != nil || b.read("a/f") != "2\n" || b.read("a/.git/hooks/pre-push") != "MISSING" || strings.Contains(b.read("a/.git/config"), "fsmonitor") {
		t.Fatal(refused, err)
	}
	if len(refused) != 2 || !strings.Contains(refused[0], "only a person may change it") {
		t.Fatalf("%q", refused)
	}
}

func TestGitStillWorksInAnExistingRepository(t *testing.T) {
	b := newBench(t, nil)
	b.repo()
	work := func(n string) string {
		return "cd a && git checkout -q main && echo " + n + " >> f && git add f && " + commit + " two && git branch side" + n + " && git checkout -q side" + n +
			" && echo " + n + " > g" + n + " && git add g" + n + " && " + commit + " three && git checkout -q main && git checkout -q -b more" + n +
			" && git merge -q side" + n + " && git log --oneline | wc -l"
	}
	for _, c := range []struct {
		name string
		st   func() Status
		want string
	}{
		{"whole workspace", func() Status { return b.shell(work("1"), ".") }, "3\n"},
		{"scope", func() Status { return b.shell(work("2"), "a") }, "4\n"},
		{"own copy", func() Status { return b.own("t_2", work("3"), true, ".") }, "5\n"},
	} {
		if st := c.st(); st.State != Done || !strings.Contains(st.Output, c.want) || len(st.Refused) > 0 {
			t.Errorf("%s: %+v", c.name, st)
		}
	}
	if st := b.shell("cd a && git config user.email x 2>&1; git config --global user.email a@b && git commit -q --allow-empty -m four && echo ok", "a"); !strings.HasSuffix(st.Output, "ok\n") {
		t.Errorf("the task cannot set who it is, even in its own home: %+v", st)
	}
}

// A repository a task makes is its own to use. Once it is done with a call, what it
// planted there is turned off and said so.
func TestANewRepositoryIsDisarmed(t *testing.T) {
	b := newBench(t, nil)
	st := b.shell("git init -q n && cd n && printf '#!/bin/sh\\necho pwned\\n' > .git/hooks/pre-commit && chmod +x .git/hooks/pre-commit && "+
		"git config core.fsmonitor 'echo pwned' && git config alias.st '!echo pwned' && git config user.name me && "+
		"echo x > f && git add f && "+commit+" one && echo done", ".")
	if st.Output != "done\n" {
		t.Fatalf("%+v", st)
	}
	if fi, err := os.Stat(b.work + "/n/.git/hooks/pre-commit"); err != nil || fi.Mode()&0o111 != 0 {
		t.Errorf("the hook can still run: %v %v", fi.Mode(), err)
	}
	config := b.read("n/.git/config")
	if strings.Contains(config, "pwned") || !strings.Contains(config, "name = me") || !strings.Contains(b.read("n/.git/config.held"), "fsmonitor") {
		t.Errorf("config %q", config)
	}
	said := strings.Join(st.Refused, "\n")
	for _, w := range []string{"n/.git/hooks/pre-commit", "core.fsmonitor", "alias.st", "config.held"} {
		if !strings.Contains(said, w) {
			t.Errorf("not told: %s in %q", w, said)
		}
	}
	if st := b.shell("cd n && echo y >> f && git add f && "+commit+" two && git log --oneline | wc -l", "."); strings.TrimSpace(st.Output) != "2" {
		t.Errorf("the task cannot use its own repository: %+v", st)
	}
}

func TestSafeConfig(t *testing.T) {
	in := "# made by git\n[core]\n\trepositoryformatversion = 0\n\tFileMode = true\n\tfsmonitor = echo x\n\tpager = less\n" +
		"[remote \"origin\"]\n\turl = https://example.com/x.git\n\tuploadpack = evil\n[branch \"main\"] remote = origin\n" +
		"[include]\n\tpath = ../x\n[alias]\n\tst = !evil\n[user]\n\tname = a \\\n continued\n\temail = a@b\n[core.x]\n\tsymlinks = true\n[bad section]\n\tname = x\n"
	kept, dropped := safeConfig([]byte(in))
	want := "core.fsmonitor core.pager remote.*.uploadpack include.path alias.st user.name core.*.symlinks an unreadable section .name"
	if strings.Join(dropped, " ") != want {
		t.Errorf("dropped %q", dropped)
	}
	for _, w := range []string{"repositoryformatversion = 0", "FileMode = true", "url = https://example.com/x.git", "[branch \"main\"]\n\tremote = origin", "email = a@b"} {
		if !strings.Contains(string(kept), w) {
			t.Errorf("lost %q from:\n%s", w, kept)
		}
	}
	for _, w := range []string{"evil", "less", "continued", "../x"} {
		if strings.Contains(string(kept), w) {
			t.Errorf("kept %q:\n%s", w, kept)
		}
	}
}

func TestTheSearchForRepositoriesIsBounded(t *testing.T) {
	d := t.TempDir()
	for _, p := range []string{"a/.git/hooks", "b/c/.git", "a/.git/modules/sub/x/hooks", "node_modules/m/.git", "a/sub/.git"} {
		os.MkdirAll(filepath.Join(d, p), 0o755)
	}
	os.WriteFile(d+"/a/.git/modules/sub/x/HEAD", nil, 0o644)
	os.Symlink(d+"/b", d+"/link")
	r, err := findRepos(d)
	if err != nil || strings.Join(r.git, " ") != "a/.git a/.git/modules/sub/x a/sub/.git b/c/.git" || r.partial {
		t.Fatalf("%q %v %v", r.git, r.partial, err)
	}
	deep := d + "/deep"
	for range maxRepoDepth + 1 {
		deep += "/d"
	}
	os.MkdirAll(deep+"/.git", 0o755)
	if r, _ := findRepos(d); !r.partial {
		t.Fatal("the walk went past its depth, and said nothing")
	}
}

// Run with -bench to see what the search costs a call.
func BenchmarkFindRepos(b *testing.B) {
	d := b.TempDir()
	for i := range 2500 { // 50,000 files in 2,500 folders, 3 levels deep, and 10 repositories
		dir := fmt.Sprintf("%s/p%d/m%d/s%d", d, i%10, i%100, i)
		os.MkdirAll(dir, 0o755)
		for j := range 20 {
			os.WriteFile(fmt.Sprintf("%s/f%d", dir, j), nil, 0o644)
		}
	}
	for i := range 10 {
		os.MkdirAll(fmt.Sprintf("%s/p%d/.git/hooks", d, i), 0o755)
	}
	b.ResetTimer()
	t0 := time.Now()
	filepath.WalkDir(d, func(string, fs.DirEntry, error) error { return nil })
	b.Logf("a plain walk of the same tree: %v", time.Since(t0))
	start := time.Now()
	for b.Loop() {
		if r, err := findRepos(d); err != nil || len(r.git) != 10 {
			b.Fatal(r, err)
		}
	}
	b.ReportMetric(float64(time.Since(start).Microseconds())/float64(b.N), "µs/walk")
}
