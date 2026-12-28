package main

import (
	"context"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"zmora/internal/core"
	"zmora/internal/fake"
	"zmora/internal/model"
)

func twoPeople(t *testing.T) (r *rig, ada, ben *person) {
	r = newPhase2(t)
	ada = r.signIn()
	token := tokenRE.FindString(words(ada.must("/people", "name", "Ben", "owner", "false")))
	jar, _ := cookiejar.New(nil)
	ben = &person{r, ada.base, &http.Client{Jar: jar, Timeout: 20 * time.Second}}
	ben.must("/login", "token", token)
	r.put("work/people/ben/diary.txt", "BEN-SECRET\n")
	return r, ada, ben
}

// An owner's workspace is all of it, but a task told to work in "." was not told
// to work in the folders of the others.
func TestAnOwnersTaskStaysOutOfTheFoldersOfOthers(t *testing.T) {
	r, _, _ := twoPeople(t)
	diary := r.work + "/people/ben/diary.txt"
	os.RemoveAll(r.work + "/people")
	look := func(change func(*core.Spec), cmds ...string) core.Task {
		var turns []fake.Turn
		for _, c := range cmds {
			turns = append(turns, fake.Turn{Action: shell(c)})
		}
		sp := brief(fake.Script{Turns: append(turns, finish())})
		sp.Output = "."
		change(&sp)
		return r.settled(r.as("ada", sp))
	}
	look(func(*core.Spec) {}, "mkdir -p people/ben; echo planted > people/ben/diary.txt")
	if _, err := os.Stat(diary); err == nil {
		t.Error("a task of the owner made ben's folder before ben had one")
	}
	r.put("work/people/ben/diary.txt", "BEN-SECRET\n")
	x := look(func(*core.Spec) {}, "ls -la people; cat people/ben/diary.txt; find . -name diary.txt", "rm -rf people/ben; mkdir -p people/ben; echo over > people/ben/diary.txt; echo mine > a.txt")
	if s := strings.Join(outputs(x), "\n"); strings.Contains(s, "BEN-SECRET") || strings.Contains(s, "/diary.txt\n") {
		t.Errorf("a task of the owner reads ben's folder: %q", s)
	}
	if b, _ := os.ReadFile(diary); string(b) != "BEN-SECRET\n" {
		t.Errorf("a task of the owner changed ben's file to %q", b)
	}
	if b, _ := os.ReadFile(r.work + "/a.txt"); string(b) != "mine\n" {
		t.Errorf("its own work is lost: %q", b)
	}
	// Through a scope that is not everything, where changes go through a layer.
	x = look(func(sp *core.Spec) { sp.Scope, sp.Output = []string{"src"}, "src" }, "cat people/ben/diary.txt; echo 1 > src/x; echo 2 > people/ben/x")
	if _, err := os.Stat(r.work + "/people/ben/x"); err == nil || strings.Contains(strings.Join(outputs(x), "\n"), "BEN-SECRET") {
		t.Errorf("reached through a smaller scope: %q", outputs(x))
	}
	// Said by name it works, and only for that one.
	r.put("work/people/cat/diary.txt", "CAT-SECRET\n")
	x = look(func(sp *core.Spec) { sp.Scope, sp.Output = []string{"people/ben"}, "people/ben/new.txt" },
		"cat people/ben/diary.txt; cat people/cat/diary.txt; echo hello > people/ben/new.txt")
	if s := strings.Join(outputs(x), "\n"); !strings.Contains(s, "BEN-SECRET") || strings.Contains(s, "CAT-SECRET") {
		t.Errorf("named ben: %q", s)
	}
	if b, _ := os.ReadFile(r.work + "/people/ben/new.txt"); string(b) != "hello\n" {
		t.Errorf("named ben, and the file is %q", b)
	}
	// A task allowed "." cannot give a helper what it was not given by name.
	kid := brief(fake.Script{Turns: []fake.Turn{{Action: shell("cat people/ben/diary.txt")}, finish()}})
	kid.Scope = []string{"people/ben"}
	p := parent(delegateTo(kid), finish())
	x = r.settled(r.as("ada", p))
	if n := len(r.kids(x.ID)); n != 0 {
		t.Errorf("%d helpers were sent into ben's folder", n)
	}
}

// Whatever decides about tasks, and every sign-in, is out of their reach.
func TestTheWorkFolderHoldsNothingOfTheHarness(t *testing.T) {
	r := newRig(t)
	r.hand.cmd.Process.Kill()
	login := r.dir() + "/logins/one"
	os.MkdirAll(login, 0o700)
	try := func(data, work string) string {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		c := exec.CommandContext(ctx, bin, "up", "--data", data, "--work", work, "--hand", r.ad, "--web", "127.0.0.1:0")
		c.Cancel = func() error { return c.Process.Signal(syscall.SIGTERM) } // it ends its hand too
		c.WaitDelay = 5 * time.Second
		out, err := c.CombinedOutput()
		if err == nil || ctx.Err() != nil {
			t.Fatalf("up with work folder %s did not refuse: %s", work, out)
		}
		return string(out) + err.Error()
	}
	data := r.dir() + "/d"
	os.MkdirAll(data+"/skills", 0o700)
	if s := try(data, data+"/skills"); !strings.Contains(s, "must be apart") {
		t.Error("the skills folder as work folder: ", s)
	}
	os.Symlink(data, r.dir()+"/link")
	if s := try(data, r.dir()+"/link/skills"); !strings.Contains(s, "must be apart") {
		t.Error("the same through a link: ", s)
	}
	m, err := model.Open(data+"/config.json", data+"/keys.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Update(func(c *model.Config) error {
		c.People = []model.Person{{Name: "ada", Owner: true}}
		c.Providers = []model.Provider{{ID: "one", Name: "One", Kind: "claude-code", Owner: "ada", LoginDir: login, Account: "a@x", Slots: 1}}
		return nil
	}, nil); err != nil {
		t.Fatal(err)
	}
	if s := try(data, filepath.Dir(login)); !strings.Contains(s, "the sign-in of One") {
		t.Error("a folder that holds a sign-in: ", s)
	}
}

// Backups hold the keys, so no command may read the folder they go to, wherever
// it is: a folder set while everything runs is refused with the reason, and no
// backup is written where a command could read it.
func TestBackupsStayOutOfReachOfTasks(t *testing.T) {
	r := newPhase2(t)
	p := r.signIn()
	shown := t.TempDir()
	kill9(r.hand)
	r.handArgs = append(r.handArgs, "--show", shown)
	r.startHand()
	for dir, why := range map[string]string{shown + "/backups": "because it is inside " + shown, r.work + "/backups": "because it is inside " + r.work,
		"/opt/backups": "because it is inside /opt"} {
		code, page := p.post("/backups", url.Values{"keep": {"3"}, "dir": {dir}})
		if code != 409 || !strings.Contains(words(page), "tasks can read "+dir+", "+why) {
			t.Errorf("%s: %d %s", dir, code, words(page))
		}
	}
	away := t.TempDir()
	p.must("/backups", "keep", "3", "dir", away)
	p.must("/backups/now")
	if made, _ := filepath.Glob(away + "/*.tgz"); len(made) != 1 {
		t.Fatalf("no backup in %s: %v", away, made)
	}
	if out, err := r.cli("backup", "--to", shown+"/now.tgz"); err == nil || !strings.Contains(out, "tasks can read "+shown) {
		t.Errorf("%v %s", err, out)
	}
	if _, err := os.Stat(shown + "/now.tgz"); err == nil {
		t.Error("a backup was written where commands read")
	}
}

// A backup folder set before up starts is one more path the hand proves no
// command can see.
func TestUpKeepsTheBackupFolderOutOfReach(t *testing.T) {
	r := newRig(t)
	kill9(r.hand)
	shown := t.TempDir()
	os.MkdirAll(r.data, 0o700)
	os.WriteFile(r.data+"/config.json", mustJSON(model.Config{BackupDir: shown + "/backups"}), 0o600)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, bin, "up", "--data", r.data, "--work", r.work, "--hand", r.ad, "--web", "127.0.0.1:0", "--show", shown)
	c.Cancel = func() error { return c.Process.Signal(syscall.SIGTERM) }
	c.WaitDelay = 5 * time.Second
	out, err := c.CombinedOutput()
	if err == nil || ctx.Err() != nil || !strings.Contains(string(out), shown+"/backups has to stay out of reach of commands") {
		t.Fatalf("%v: %s", err, out)
	}
}

// Shown to every command, the daemon's keys would be read by any of them.
func TestUpRefusesToShowItsOwnFiles(t *testing.T) {
	r := newRig(t)
	kill9(r.hand)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, bin, "up", "--data", r.data, "--work", r.work, "--hand", r.ad, "--web", "127.0.0.1:0", "--show", r.dir())
	c.Cancel = func() error { return c.Process.Signal(syscall.SIGTERM) }
	c.WaitDelay = 5 * time.Second
	out, err := c.CombinedOutput()
	if err == nil || ctx.Err() != nil || !strings.Contains(string(out), "has to stay out of reach of commands") || !strings.Contains(string(out), "(--show)") {
		t.Fatalf("%v: %s", err, out)
	}
}
