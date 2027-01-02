package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"zmora/internal/core"
	"zmora/internal/daemon"
	"zmora/internal/fake"
	"zmora/internal/hand"
)

func (r *rig) cli(args ...string) (string, error) {
	c := exec.Command(bin, append(args, "--data", r.data)...)
	out, err := c.CombinedOutput()
	return string(out), err
}

// A backup made while tasks run brings everything back, and going back to it does
// not run a command again that ran since.
func TestBackupAndRestore(t *testing.T) {
	r := newRig(t)
	kill9(r.hand)
	r.hdir = r.data + "/hand" // where "up" puts it
	r.startHand()
	r.startDaemon()
	r.waitUp()
	first := r.create(fake.Script{Turns: []fake.Turn{{Action: shell("echo one >> ran")}, finish("ran")}})
	r.settled(first)
	os.MkdirAll(r.data+"/skills/mine", 0o700)
	os.WriteFile(r.data+"/skills/mine/SKILL.md", []byte("x"), 0o600)
	// In the middle of the second task: it has asked for its command, nothing more.
	second := r.create(fake.Script{Turns: []fake.Turn{{Action: shell("sleep 1; echo two >> ran")}, finish("ran")}})
	r.until(10*time.Second, "second task's command", func() bool { return len(r.task(second).Steps) > 0 })
	out, err := r.cli("backup")
	if err != nil {
		t.Fatal(out)
	}
	file := strings.TrimSpace(out)
	if fi, err := os.Stat(file); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("%v %v", fi, err)
	}
	r.settled(second)
	third := r.create(fake.Script{Turns: []fake.Turn{{Action: shell("echo three >> ran")}, finish("ran")}})
	r.settled(third)

	if out, err := r.cli("restore", file); err == nil || !strings.Contains(out, "stop it first") {
		t.Fatalf("restored under a running daemon: %s", out)
	}
	kill9(r.daemon)
	if out, err := r.cli("restore", file); err == nil || !strings.Contains(out, "hand is still running") {
		t.Fatalf("restored under a running hand: %s", out)
	}
	kill9(r.hand)
	bad := filepath.Join(t.TempDir(), "bad.tgz")
	b, _ := os.ReadFile(file)
	os.WriteFile(bad, b[:len(b)/2], 0o600)
	if out, err := r.cli("restore", bad); err == nil {
		t.Fatalf("restored half a file: %s", out)
	}
	if es, _ := filepath.Glob(r.dir() + "/data*"); len(es) != 2 { // data and its backups
		t.Fatalf("a refused restore left something: %v", es)
	}
	if out, err = r.cli("restore", file); err != nil {
		t.Fatal(out)
	}
	r.startHand()
	r.startDaemon()
	r.waitUp()
	if x := r.settled(second); x.State != core.StateDone {
		t.Fatalf("%s %s", x.State, x.Detail)
	}
	if got := r.lines(); got["one"] != 1 || got["two"] != 1 || got["three"] != 1 {
		t.Fatalf("commands ran %v", got)
	}
	if r.task(first).State != core.StateDone || r.task(third).ID != "" {
		t.Fatal("the wrong tasks are back")
	}
	if b, _ := os.ReadFile(r.data + "/skills/mine/SKILL.md"); string(b) != "x" {
		t.Fatal("the skills are not back")
	}
	if es, _ := filepath.Glob(r.dir() + "/data.before-restore-*/zmora.db"); len(es) != 1 {
		t.Fatal("what was there before is gone")
	}
}

// Only the daemon's own old backups go, and a stranger's file in the folder stays.
func TestOldBackupsGo(t *testing.T) {
	r := newRig(t)
	r.startDaemon()
	r.waitUp()
	dir := daemon.BackupsDir(r.data)
	os.MkdirAll(dir, 0o700)
	for _, n := range []string{"zmora-20200101-000000.tgz", "zmora-20200102-000000.tgz", "zmora-20200103-000000.tgz", "zmora-20200104-000000.tgz",
		"zmora-20200105-000000.tgz", "zmora-20200106-000000.tgz", "zmora-20200107-000000.tgz", "holiday.tgz"} {
		os.WriteFile(dir+"/"+n, nil, 0o600)
	}
	if out, err := r.cli("backup"); err != nil {
		t.Fatal(out)
	}
	es, _ := os.ReadDir(dir)
	if len(es) != 8 || es[0].Name() != "holiday.tgz" || es[1].Name() != "zmora-20200102-000000.tgz" {
		t.Fatalf("%v", es)
	}
}

// What "up" starts it also ends, even when the hand was left over from a crash.
func TestUpLeavesNoHandBehind(t *testing.T) {
	r := newRig(t)
	kill9(r.hand)
	r.hand, r.hdir = nil, r.data+"/hand"
	up := func() *proc {
		p := r.spawn(nil, "up", "--data", r.data, "--work", r.work, "--web", "127.0.0.1:0", "--hand", r.ad)
		r.waitUp()
		return p
	}
	hello := func() int {
		b, _ := os.ReadFile(r.hdir + "/token")
		h, err := hand.NewClient("http://"+r.ad, strings.TrimSpace(string(b))).Hello(context.Background())
		if err != nil {
			return 0
		}
		return h.PID
	}
	p := up()
	pid := hello()
	kill9(p)
	if hello() != pid || pid == 0 {
		t.Fatal("the hand did not outlive the crash")
	}
	p = up()
	if hello() != pid {
		t.Fatal("a second hand was started")
	}
	p.cmd.Process.Signal(syscall.SIGTERM)
	<-p.died
	if hello() != 0 || alive(pid) {
		t.Fatal("the hand is still there")
	}

	// One that no longer answers has not ended yet: it is made to.
	p = up()
	pid = hello()
	kill9(p)
	p = up()
	syscall.Kill(pid, syscall.SIGSTOP)
	t.Cleanup(func() { syscall.Kill(pid, syscall.SIGKILL) })
	p.cmd.Process.Signal(syscall.SIGTERM)
	<-p.died
	if pid == 0 || alive(pid) {
		t.Fatal("a hand that hangs was left behind")
	}
}

// alive is false for a process that has ended, also before its parent noticed.
func alive(pid int) bool {
	b, err := os.ReadFile("/proc/" + itoa(pid) + "/stat")
	_, state, _ := strings.Cut(string(b), ") ")
	return err == nil && !strings.HasPrefix(state, "Z") && !strings.HasPrefix(state, "X")
}

func TestServiceFile(t *testing.T) {
	got := unitText([]string{"/opt/a b/zmora", "up", "--work", `/x/100%/"q"$y`})
	if !strings.Contains(got, `ExecStart="/opt/a b/zmora" "up" "--work" "/x/100%%/\"q\"$$y"`+"\n") {
		t.Fatal(got)
	}
	file := t.TempDir() + "/zmora.service"
	os.WriteFile(file, []byte(strings.ReplaceAll(got, "/opt/a b/zmora", "/bin/true")), 0o600)
	if _, err := exec.LookPath("systemd-analyze"); err != nil {
		t.Skip("no systemd here")
	}
	out, err := exec.Command("systemd-analyze", "verify", "--user", file).CombinedOutput()
	if strings.Contains(string(out), "Failed to lookup RuntimeDirectory") {
		t.Skipf("systemd-analyze here, but no user manager to verify with: %s", out)
	}
	if err != nil || strings.Contains(string(out), file) {
		t.Fatalf("%v %s", err, out)
	}
}

func TestUsageIsKept(t *testing.T) {
	r := newRig(t)
	// Ten days: only the last seven count. The log grew by 1 MB a day.
	var b strings.Builder
	for i := 240; i > 0; i-- {
		at := time.Now().UTC().Add(-time.Duration(i) * time.Hour)
		b.WriteString(at.Format(time.RFC3339) + " 20000000 " + itoa((240-i)<<20/24) + " 0 0 0 0\n")
	}
	os.MkdirAll(r.data, 0o700)
	os.WriteFile(r.data+"/usage.txt", []byte(b.String()), 0o600)
	r.startDaemon()
	r.waitUp()
	var u daemon.Used
	r.until(5*time.Second, "a sample at the start", func() bool {
		return call(r.data, "GET", "/usage", nil, &u) == nil && u.Samples == 168
	})
	if u.Days < 6.9 || u.Days > 7.01 || u.Memory < 1<<20 || u.MostEver < 20000000 {
		j, _ := json.Marshal(u)
		t.Fatalf("%s", j)
	}
}
