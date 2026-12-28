package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"zmora/internal/core"
	"zmora/internal/daemon"
	"zmora/internal/fake"
	"zmora/internal/store"
)

const nextVersion = "v99.0.0-test"

var (
	nextOnce sync.Once
	nextBin  string
	nextErr  string
)

// next is the program built the way the Makefile builds it, as a version of its own.
func next(t *testing.T) string {
	t.Helper()
	nextOnce.Do(func() {
		p := filepath.Join(filepath.Dir(bin), "zmora-next")
		out, err := exec.Command("go", "build", "-ldflags=-X main.version="+nextVersion+" -X main.commit=feedc0ffee00", "-o", p, ".").CombinedOutput()
		if err != nil {
			nextErr = string(out)
			return
		}
		nextBin = p
	})
	if nextBin == "" {
		t.Fatal(nextErr)
	}
	return nextBin
}

func TestVersion(t *testing.T) {
	for _, arg := range []string{"version", "--version"} {
		out, err := exec.Command(bin, arg).CombinedOutput()
		if err != nil || !strings.Contains(string(out), "built with "+runtime.Version()) || !strings.Contains(string(out), "commit ") {
			t.Fatalf("%s: %v %s", arg, err, out)
		}
	}
	out, err := exec.Command(next(t), "version").CombinedOutput()
	if err != nil || !strings.HasPrefix(string(out), "zmora "+nextVersion+"\ncommit feedc0ffee00\n") {
		t.Fatalf("%v %s", err, out)
	}
}

// builds lists the versions recorded in the log, reading it while nothing runs.
func (r *rig) builds() (out []core.Build) {
	r.t.Helper()
	st, err := store.Peek(r.data + "/zmora.db")
	if err != nil {
		r.t.Fatal(err)
	}
	defer st.Close()
	evs, err := st.Events("", 0, 0)
	if err != nil {
		r.t.Fatal(err)
	}
	for _, ev := range evs {
		if ev.Type == core.EvSystemVersion {
			var b core.Build
			json.Unmarshal(ev.Payload, &b)
			out = append(out, b)
		}
	}
	return out
}

func (r *rig) output() string { b, _ := os.ReadFile(r.dir() + "/log"); return string(b) }

// fails starts the daemon and expects it to stop by itself.
func (r *rig) fails(args ...string) string {
	r.t.Helper()
	r.daemonArgs = args
	defer func() { r.daemonArgs = nil }()
	before := len(r.output())
	r.startDaemon()
	select {
	case <-r.daemon.died:
	case <-time.After(20 * time.Second):
		r.t.Fatal("the daemon did not stop")
	}
	if r.daemon.err == nil {
		r.t.Fatal("the daemon ended without an error")
	}
	return r.output()[before:]
}

var backupRE = regexp.MustCompile(`A backup from before this version \(` + nextVersion + `\) is in (\S+)\n`)

func TestAnUpgradeBacksUpFirst(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root can write where the test takes that away")
	}
	r := newRig(t)
	backups := daemon.BackupsDir(r.data)
	start := func() {
		t.Helper()
		r.startDaemon()
		r.waitUp()
		kill9(r.daemon)
	}
	start()
	start()
	if _, err := os.Stat(backups); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a backup of a fresh data folder: %v", err)
	}
	was := r.builds()
	if len(was) != 1 || was[0].Version == "" || was[0].Go != runtime.Version() {
		t.Fatalf("versions recorded: %+v", was)
	}

	r.bin = next(t)
	start()
	m := backupRE.FindStringSubmatch(r.output())
	if m == nil || filepath.Dir(m[1]) != backups {
		t.Fatalf("no backup is named:\n%s", r.output())
	}
	if _, err := os.Stat(m[1]); err != nil {
		t.Fatal(err)
	}
	if b := r.builds(); len(b) != 2 || b[1] != (core.Build{Version: nextVersion, Commit: "feedc0ffee00", Go: runtime.Version()}) {
		t.Fatalf("versions recorded: %+v", b)
	}

	// Back to the first one, where no backup can be made.
	r.bin = ""
	os.Chmod(backups, 0o500)
	defer os.Chmod(backups, 0o700)
	out := r.fails()
	for _, want := range []string{"last used by version " + nextVersion, "did not work", "Nothing was changed", "--skip-upgrade-backup"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in: %s", want, out)
		}
	}
	if b := r.builds(); len(b) != 2 {
		t.Fatalf("it went on: %+v", b)
	}
	r.daemonArgs = []string{"--skip-upgrade-backup"}
	start()
	if !strings.Contains(r.output(), "no backup was made, as asked") {
		t.Fatal(r.output())
	}
	if b := r.builds(); len(b) != 3 || b[2] != was[0] {
		t.Fatalf("versions recorded: %+v", b)
	}
}

// Settings of a newer format are not read as an error of JSON, and nothing is changed.
func TestSettingsOfANewerVersion(t *testing.T) {
	r := newRig(t)
	r.startDaemon()
	r.waitUp()
	kill9(r.daemon)
	newer := []byte(`{"format": 99, "people": [], "something": "new"}`)
	if err := os.WriteFile(r.data+"/config.json", newer, 0o600); err != nil {
		t.Fatal(err)
	}
	out := r.fails()
	for _, want := range []string{"config.json is of format 99, and this version reads up to 1. A newer version of Zmora wrote it.",
		"zmora restore FILE", "The backups are in " + daemon.BackupsDir(r.data) + "."} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in: %s", want, out)
		}
	}
	if b, _ := os.ReadFile(r.data + "/config.json"); string(b) != string(newer) {
		t.Fatalf("it was changed: %s", b)
	}
}

// A memory index of another format is made again from the log by itself. The file
// is kept, since its vectors are not in the log.
func TestAMemoryIndexOfAnotherFormatIsMadeAgain(t *testing.T) {
	r := newPhase2(t)
	first := r.settled(r.must(brief(fake.Script{Turns: []fake.Turn{finish()}})))
	sp := brief(fake.Script{Turns: []fake.Turn{use("remember", map[string]any{"claim": "The site is deployed to alpha", "subject": "deploy target",
		"value": "alpha", "source": first.ID, "confidence": 0.9}), finish()}})
	sp.Capabilities = []string{core.ClassRead, core.ClassWork, "memory"}
	r.settled(r.must(sp))
	before := words(r.signIn().get("/memory"))
	if !strings.Contains(before, "deployed to alpha") {
		t.Fatal(before)
	}
	kill9(r.daemon)
	format := func(path string) (v int) {
		t.Helper()
		db, err := sql.Open("sqlite", path)
		if err == nil {
			err = db.QueryRow(`PRAGMA user_version`).Scan(&v)
			db.Close()
		}
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	db, _ := sql.Open("sqlite", r.data+"/memory.db")
	if _, err := db.Exec(`PRAGMA user_version=99`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	r.startDaemon()
	r.waitUp()
	m := regexp.MustCompile(`of another format \(99; this version uses 1\); it was moved to (\S+) and is made again from the log`).FindStringSubmatch(r.output())
	if m == nil {
		t.Fatal(r.output())
	}
	if format(m[1]) != 99 || format(r.data+"/memory.db") != 1 {
		t.Fatal("the old file is not kept, or the new one is not of this format")
	}
	if after := words(r.signIn().get("/memory")); strings.Count(after, "deployed to alpha") != strings.Count(before, "deployed to alpha") {
		t.Fatalf("before %s\nafter %s", before, after)
	}
}

// What a newer version wrote in the log is not skipped: nothing starts on it.
func TestRecordsOfANewerVersionAreNotSkipped(t *testing.T) {
	for _, x := range []struct{ task, typ, v, want string }{
		{"", "future.thing", "1", `a kind this version does not know ("future.thing"`},
		{"task", "task.future_step", "1", `a kind this version does not know ("task.future_step"`},
		{"", core.EvSettings, "2", `"settings.changed" records of a newer format (2; this version reads up to 1)`},
	} {
		r := newRig(t)
		r.startDaemon()
		r.waitUp()
		id := r.create(fake.Script{Turns: []fake.Turn{finish()}})
		r.settled(id)
		kill9(r.daemon)
		if x.task != "" {
			x.task = id
		}
		db, err := sql.Open("sqlite", r.data+"/zmora.db")
		if err != nil {
			t.Fatal(err)
		}
		_, err = db.Exec(`INSERT INTO events(ts,profile,task_id,type,v,payload) VALUES('2030-01-01T00:00:00Z','system',NULLIF(?,''),?,?,'{}')`, x.task, x.typ, x.v)
		db.Close()
		if err != nil {
			t.Fatal(err)
		}
		out := r.fails()
		for _, want := range []string{x.want, "A newer version of Zmora wrote it", "zmora restore FILE", "The backups are in " + daemon.BackupsDir(r.data) + "."} {
			if !strings.Contains(out, want) {
				t.Errorf("%s: no %q in: %s", x.typ, want, out)
			}
		}
		if out, err := r.cli("rebuild"); err == nil || !strings.Contains(out, x.want) {
			t.Errorf("rebuild: %v %s", err, out)
		}
	}
}
