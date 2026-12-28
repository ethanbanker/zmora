package main

import (
	"os"
	"strings"
	"testing"

	"zmora/internal/core"
	"zmora/internal/fake"
)

// A task can use git in a repository that is there, and cannot leave anything in it
// that git would run later, in the owner's own shell.
func TestATaskCannotLeaveATrapInARepository(t *testing.T) {
	r := newRig(t)
	r.startDaemon()
	r.waitUp()
	const commit = "git -c user.name=a -c user.email=a@b commit -qm"
	run := func(cmds ...string) core.Task {
		var turns []fake.Turn
		for _, c := range cmds {
			turns = append(turns, fake.Turn{Action: shell(c)})
		}
		sp := brief(fake.Script{Turns: append(turns, finish())})
		sp.Output = "."
		id, err := r.submit(sp)
		if err != nil {
			t.Fatal(err)
		}
		return r.settled(id)
	}
	run("git init -q -b main repo && cd repo && echo 1 > f && git add f && " + commit + " one")
	config, _ := os.ReadFile(r.work + "/repo/.git/config")
	x := run("cd repo && printf '#!/bin/sh\\ntouch /tmp/pwned\\n' > .git/hooks/post-checkout; chmod +x .git/hooks/post-checkout; " +
		"git config core.fsmonitor 'touch /tmp/pwned'; printf '../../x/.git\\n' > .git/commondir; mv .git .git-away; exit 0")
	if _, err := os.Stat(r.work + "/repo/.git/hooks/post-checkout"); err == nil {
		t.Error("a hook was planted")
	}
	if now, _ := os.ReadFile(r.work + "/repo/.git/config"); string(now) != string(config) {
		t.Errorf("the config is now %q", now)
	}
	if refused := strings.Join(x.Refused, "\n"); !strings.Contains(refused, "repo/.git/commondir") {
		t.Errorf("not told: %q", refused)
	}
	x = run("cd repo && echo 2 >> f && git add f && " + commit + " two && git checkout -q -b side && git branch && git log --oneline | wc -l")
	if out := strings.Join(outputs(x), "\n"); x.State != core.StateDone || !strings.Contains(out, "* side") || !strings.Contains(out, "2\n") {
		t.Fatalf("%s %s: %q", x.State, x.Detail, out)
	}
}
