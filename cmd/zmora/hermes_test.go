package main

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"zmora/internal/core"
	"zmora/internal/model"
	"zmora/internal/skill"
)

// An invented folder of another agent harness, in its documented shapes, with
// fields nobody here knows.
var hermesFolder = map[string]string{
	"SOUL.md": "Be brief. Ask before anything that cannot be undone.\n",
	"skills/notes/daily-notes/SKILL.md": "---\nname: daily-notes\ndescription: Keeps a short note of each day.\nversion: 0.3.0\n" +
		"metadata:\n  hermes:\n    tags: [notes]\n---\nWrite three lines a day.\n",
	"skills/devops/bundled/SKILL.md": "---\nname: bundled\ndescription: Came with the program.\nlicense: MIT\n---\nDo things.\n",
	"cron/jobs.json": `{"jobs": [
  {"id": "a1", "name": "Morning summary", "prompt": "Summarise what changed in the work folder yesterday.",
   "schedule": {"kind": "cron", "expr": "0 9 * * *", "display": "0 9 * * *"}, "deliver": "telegram:12345",
   "skills": ["daily-notes"], "enabled": true, "repeat": {"times": null, "completed": 4}, "next_run_at": "2026-12-26T09:00:00"},
  {"id": "b2", "prompt": "Check the disk is not full.", "schedule": {"kind": "interval", "minutes": 30}, "something_new": [1, 2]},
  {"id": "c3", "name": "Remind me", "prompt": "Say hello.", "schedule": {"kind": "once", "run_at": "2026-12-31T10:00:00"}},
  {"id": "d4", "name": "Odd one", "prompt": "Count.", "schedule": "every 45m"},
  {"id": "e5", "name": "No words", "prompt": "", "schedule": "0 1 * * *"}
], "updated_at": "2026-12-24T00:00:00"}`,
	// What must never be read or copied.
	"auth.json":                     `{"providers": {"x": {"access_token": "PLANTED-SECRET-auth"}}}`,
	"config.yaml":                   "model:\n  api_key: PLANTED-SECRET-config\n",
	"memories/MEMORY.md":            "The key is PLANTED-SECRET-memory\n",
	"skills/notes/daily-notes/.env": "KEY=PLANTED-SECRET-skill",
	"sessions/s1.json":              `{"text": "PLANTED-SECRET-session"}`,
}

func TestImportHermes(t *testing.T) {
	r := newRig(t)
	r.twoPeopleConfig()
	dir := plant(t, hermesFolder)
	// Opening this would hang: the import must not even try.
	if err := syscall.Mkfifo(filepath.Join(dir, ".env"), 0o600); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, bin, append([]string{"import", "hermes", dir, "--data", r.data}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		if strings.Contains(string(out), "PLANTED") || strings.Contains(string(out), "12345") {
			t.Fatalf("it printed a secret:\n%s", out)
		}
		return string(out)
	}
	if out, err := r.cli("import", "hermes", dir); err == nil || !strings.Contains(out, "--profile") {
		t.Fatalf("for nobody: %v %s", err, out)
	}
	r.startDaemon()
	r.waitUp()

	out := run("--profile", "ada")
	for _, want := range []string{
		"would be taken from SOUL.md",
		"Would bring in 1 skill", "daily-notes", "left out: version, metadata",
		"devops/bundled/SKILL.md: its licence is MIT, but the licence text is not with it",
		"Would add 2 schedules, switched off", "Morning summary, at 0 9 * * *", "it sent its answer to telegram", "it used the skills daily-notes",
		"Check the disk is not full., at */30 * * * *", "here it runs at fixed times",
		"Remind me: it was to run only once", "Odd one: it runs every 45 minutes", "No words: it has nothing to do", "it used the skills daily-notes; attach",
		".env: keys are never read", "auth.json: sign-ins are never read", "config.yaml:", "memories:", "sessions: past conversations",
		"Nothing was written",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("%q is not in:\n%s", want, out)
		}
	}
	var here []core.Schedule
	call(r.data, "GET", "/people/ada/schedules", nil, &here)
	if c, _ := model.Load(r.data + "/config.json"); len(here) != 0 || c.People[0].Persona != "" {
		t.Fatal("it changed something without --write")
	}
	if _, err := os.Stat(r.data + "/skills"); err == nil {
		t.Fatal("it wrote skills without --write")
	}

	out = run("--profile", "ada", "--write")
	if call(r.data, "GET", "/people/ada/schedules", nil, &here); len(here) != 2 || here[0].Enabled || here[1].Enabled {
		t.Fatalf("%+v\n%s", here, out)
	}
	if c, _ := model.Load(r.data + "/config.json"); c.People[0].Persona != "Be brief. Ask before anything that cannot be undone." {
		t.Fatalf("persona %q", c.People[0].Persona)
	}
	b, err := os.ReadFile(r.data + "/skills/people/ada/imported/daily-notes.md")
	if s, perr := skill.Parse(string(b)); err != nil || perr != nil || s.Status != skill.Draft || s.Source != "" {
		t.Fatalf("%v %v %+v", err, perr, s)
	}

	// A second time changes nothing, and says so.
	if out = run("--profile", "ada", "--write"); !strings.Contains(out, "Nothing to change") || !strings.Contains(out, "Here already, unchanged: 2 schedules") {
		t.Fatal(out)
	}
	if call(r.data, "GET", "/schedules", nil, &here); len(here) != 2 {
		t.Fatalf("%d schedules now", len(here))
	}
	// Somebody else's persona is not replaced.
	if out = run("--profile", "ben", "--write"); !strings.Contains(out, "Added 2 schedules") {
		t.Fatal(out)
	}
	os.WriteFile(dir+"/SOUL.md", []byte("Be chatty."), 0o600)
	if out = run("--profile", "ada", "--write"); !strings.Contains(out, "is set here already, and differs; it is left as it is") {
		t.Fatal(out)
	}

	// Nothing of what was planted got anywhere.
	filepath.WalkDir(r.data, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if b, _ := os.ReadFile(p); bytes.Contains(b, []byte("PLANTED")) {
				t.Errorf("%s holds a secret", p)
			}
		}
		return nil
	})
}

// A file that leads elsewhere is not read: it could lead to a key.
func TestImportHermesFollowsNoLink(t *testing.T) {
	r := newRig(t)
	r.twoPeopleConfig()
	secret := plant(t, map[string]string{"key": "PLANTED-SECRET-linked"})
	dir := t.TempDir()
	os.Symlink(secret+"/key", dir+"/SOUL.md")
	os.MkdirAll(dir+"/cron", 0o700)
	os.WriteFile(dir+"/auth.json", []byte(`["PLANTED-SECRET-inside"]`), 0o600)
	os.Symlink("../auth.json", dir+"/cron/jobs.json") // inside the folder, and still a key
	out, err := r.cli("import", "hermes", dir, "--profile", "ada")
	if err != nil || strings.Contains(out, "PLANTED") || !strings.Contains(out, "SOUL.md is not a plain file") || !strings.Contains(out, "cron/jobs.json is not a plain file") {
		t.Fatalf("%v %s", err, out)
	}
}
