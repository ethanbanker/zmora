package scripts

import (
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The test texts are put together from parts, so that public.sh run on this
// repository does not find them here.
var (
	lanAddress  = "192.168." + "1.20"
	tailnet     = "100.101." + "2.3"
	personsHome = "/home/" + "somebody/notes"
	realMail    = "kim@" + "mailhost.net"
	placeholder = "REPLACE" + "-ME"
)

func base() map[string]string {
	return map[string]string{
		"LICENSE":             "a licence\n",
		"README.md":           "Made-up places are fine: 10.0.0.5, 192.0.2.4, /home/you, /mnt/backup, ann@example.com, Bo@Example.COM, count-lines@1.2.0, zorblaxes.\n",
		"go.mod":              "module fixture\n\ngo 1.22\n",
		"a.go":                "package fixture\n\nfunc A() int { return 1 }\n",
		"a_test.go":           "package fixture\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {\n\tif A() != 1 {\n\t\tt.Fatal()\n\t}\n}\n",
		"REPORT.md":           "the owner's report\n",
		"docs/SPEC.md":        "the owner's spec\n",
		"accept/compare.py":   "only for the owner\n",
		"accept/phase0.sh":    "for everyone\n",
		"docs/guide/index.md": "the guide\n",
	}
}

// fixture is a repository with these files and this public.sh, all committed.
func fixture(t *testing.T, files map[string]string) string {
	t.Helper()
	repo := t.TempDir()
	script, err := os.ReadFile("public.sh")
	if err != nil {
		t.Fatal(err)
	}
	files["scripts/public.sh"] = string(script)
	for name, text := range files {
		p := filepath.Join(repo, name)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"-c", "user.name=t", "-c", "user.email=t@example.org", "commit", "-qm", "x"}} {
		if out, err := git(repo, args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	return repo
}

func git(dir string, args ...string) *exec.Cmd {
	c := exec.Command("git", args...)
	c.Dir = dir
	c.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	return c
}

func public(t *testing.T, repo string, args ...string) (string, string, error) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "public")
	c := exec.Command("bash", append([]string{filepath.Join(repo, "scripts/public.sh")}, append(args, dir)...)...)
	out, err := c.CombinedOutput()
	return string(out), dir, err
}

func words(t *testing.T) string {
	f := filepath.Join(t.TempDir(), "words")
	os.WriteFile(f, []byte("# names that must not be published\nZorblax\n\n"), 0o600)
	return f
}

func needTools(t *testing.T) {
	for _, tool := range []string{"git", "bash", "go"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " is not installed")
		}
	}
}

func TestPublicCopyLeavesOutThePapers(t *testing.T) {
	needTools(t)
	out, dir, err := public(t, fixture(t, base()), "--words", words(t))
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	for _, f := range []string{"README.md", "accept/phase0.sh", "docs/guide/index.md", "LICENSE"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Errorf("%s is missing", f)
		}
	}
	for _, f := range []string{"REPORT.md", "docs/SPEC.md", "accept/compare.py"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err == nil {
			t.Errorf("%s was copied", f)
		}
	}
}

func TestPublicCopyRefuses(t *testing.T) {
	needTools(t)
	for name, c := range map[string]struct {
		change func(map[string]string)
		says   string
	}{
		"no licence":         {func(f map[string]string) { delete(f, "LICENSE") }, "no LICENSE file"},
		"a local address":    {func(f map[string]string) { f["notes.txt"] = "the printer is at " + lanAddress }, "private address: notes.txt:1:" + lanAddress},
		"a tailnet address":  {func(f map[string]string) { f["x.go"] = "package fixture\n\nconst at = \"" + tailnet + "\"\n" }, "private address: x.go:3:" + tailnet},
		"a person's folder":  {func(f map[string]string) { f["notes.txt"] = "see " + personsHome }, "path of a person"},
		"a mail address":     {func(f map[string]string) { f["notes.txt"] = "write to " + realMail }, "mail address"},
		"the placeholder":    {func(f map[string]string) { f["SECURITY.md"] = "Mail " + placeholder }, "placeholder still there"},
		"a listed word":      {func(f map[string]string) { f["notes.txt"] = "Greetings from zorblax." }, "listed word: notes.txt:1:zorblax"},
		"a listed file name": {func(f map[string]string) { f["people/zorblax.txt"] = "x" }, "listed word in a file name: people/zorblax.txt"},
		"tests that do not build": {func(f map[string]string) {
			f["b_test.go"] = "package fixture\n\nimport \"testing\"\n\nfunc TestB(t *testing.T) { B() }\n"
		}, "do not build"},
	} {
		t.Run(name, func(t *testing.T) {
			files := base()
			c.change(files)
			out, dir, err := public(t, fixture(t, files), "--words", words(t))
			if err == nil || !strings.Contains(out, c.says) {
				t.Fatalf("want a refusal saying %q, got %v: %s", c.says, err, out)
			}
			if _, err := os.Stat(dir); err == nil {
				t.Error("a refused copy was left behind")
			}
		})
	}
}

var ownWords = flag.String("words", os.Getenv("ZMORA_PUBLIC_WORDS"), "the owner's list of words for public.sh")

// This repository has to stay publishable. -words or ZMORA_PUBLIC_WORDS names the
// owner's own list of words; without it the other checks still apply. Only what is
// committed is seen.
func TestThisRepositoryCanBePublished(t *testing.T) {
	needTools(t)
	root, _ := filepath.Abs("..")
	if git(root, "rev-parse", "--git-dir").Run() != nil {
		t.Skip("not in a git repository, such as a public copy")
	}
	clone := filepath.Join(t.TempDir(), "clone")
	if out, err := git(root, "clone", "-q", root, clone).CombinedOutput(); err != nil {
		t.Fatalf("git clone: %v: %s", err, out)
	}
	var args []string
	if *ownWords != "" {
		args = []string{"--words", *ownWords}
	}
	if out, _, err := public(t, clone, args...); err != nil {
		t.Fatalf("%v:\n%s", err, out)
	}
}
