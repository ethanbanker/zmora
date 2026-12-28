package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"zmora/internal/core"
	"zmora/internal/daemon"
	"zmora/internal/fake"
)

func (r *rig) file(name string) string {
	b, err := os.ReadFile(r.work + "/" + name)
	if err != nil {
		return "MISSING"
	}
	return string(b)
}

func (r *rig) kids(id string) (out []core.Task) {
	r.t.Helper()
	var all []core.Task
	if err := call(r.data, "GET", "/tasks", nil, &all); err != nil {
		r.t.Fatal(err)
	}
	for _, k := range all {
		if k.Spec.ParentID == id {
			out = append(out, k)
		}
	}
	return out
}

func owns(check string, turns ...fake.Turn) core.Spec {
	sp := brief(fake.Script{Turns: turns})
	sp.Output, sp.Verification, sp.OwnCopy = "out.txt", check, true
	return sp
}

func TestAnOwnCopyArrivesOnlyWhenItPassed(t *testing.T) {
	r := up(t)
	os.WriteFile(r.work+"/out.txt", []byte("before\n"), 0o644)
	id := r.must(owns("$ grep -q good out.txt",
		fake.Turn{Action: shell("echo bad > out.txt")}, finish("out.txt"),
		fake.Turn{SleepMS: 1500, Action: shell("echo good > out.txt")}, finish("out.txt")))
	r.until(10*time.Second, "the first check to fail", func() bool { return r.task(id).Failures == 1 })
	if got := r.file("out.txt"); got != "before\n" {
		t.Fatalf("others saw unfinished work: %q", got)
	}
	if x := r.settled(id); x.State != core.StateDone || r.file("out.txt") != "good\n" {
		t.Fatalf("%s %s %q", x.State, x.Detail, r.file("out.txt"))
	}

	// Without a check of its own the files still have to get there.
	sp := owns("a person looks at it", fake.Turn{Action: shell("echo seen > out.txt")}, finish("out.txt"))
	if x := r.settled(r.must(sp)); x.State != core.StateDone || r.file("out.txt") != "seen\n" {
		t.Fatalf("%s %s %q", x.State, x.Detail, r.file("out.txt"))
	}
}

// Two helpers change the same file at the same time and neither loses its work.
func TestTwoHelpersOnOneFile(t *testing.T) {
	r := up(t)
	os.WriteFile(r.work+"/out.txt", []byte("base\n"), 0o644)
	add := func(who string) core.Spec {
		return owns("$ grep -q "+who+" out.txt",
			fake.Turn{Action: shell("echo " + who + " >> out.txt; sleep 0.4")}, finish("out.txt"),
			fake.Turn{Action: shell("cat /tmp/theirs/out.txt > out.txt; echo " + who + " >> out.txt")}, finish("out.txt"))
	}
	id := r.must(parent(delegateTo(add("ada"), add("ben")), finish()))
	if x := r.settled(id); x.State != core.StateDone {
		t.Fatalf("%s %s", x.State, x.Detail)
	}
	got := r.file("out.txt")
	if strings.Count(got, "base") != 1 || strings.Count(got, "ada") != 1 || strings.Count(got, "ben") != 1 {
		t.Fatalf("somebody's work was lost: %q", got)
	}
	failed := 0
	for _, k := range r.kids(id) {
		failed += r.count(k.ID, core.EvAttemptFailed)
	}
	if failed != 1 {
		t.Fatalf("%d were told about the other, want 1", failed)
	}
}

// racers each write a file of their own and all pass, so nothing but the harness
// keeps two of them from being kept.
func racers(attempts int, sleep string) core.Spec {
	sp := owns("$ ls won/* && sleep "+sleep,
		fake.Turn{Action: shell("mkdir -p won; echo x > won/$(cat /proc/sys/kernel/random/uuid)")}, finish("won"))
	sp.Output, sp.Attempts, sp.OwnCopy = "won", attempts, false
	return sp
}

func (r *rig) oneKept(id string, attempts int) {
	r.t.Helper()
	done, outran := 0, 0
	for _, k := range r.kids(id) {
		switch {
		case k.State == core.StateDone:
			done++
		case k.State == core.StateKilled && k.Detail == core.Outran:
			outran++
		default:
			r.t.Fatalf("an attempt ended %s: %s %s", k.State, k.Reason, k.Detail)
		}
	}
	if done != 1 || outran != attempts-1 {
		r.t.Fatalf("%d kept and %d ended of %d", done, outran, attempts)
	}
	if won, _ := os.ReadDir(r.work + "/won"); len(won) != 1 {
		r.t.Fatalf("files of %d attempts were kept", len(won))
	}
}

func TestOfSeveralAttemptsOneIsKept(t *testing.T) {
	r := up(t)
	for range 5 {
		os.RemoveAll(r.work + "/won")
		id := r.must(parent(delegateTo(racers(4, "0.2")), finish()))
		if x := r.settled(id); x.State != core.StateDone {
			t.Fatalf("%s %s", x.State, x.Detail)
		}
		r.oneKept(id, 4)
	}
	r.checkReplay()
}

// uneven is a race where the second attempt gives up and the third would take long.
func uneven() core.Spec {
	sp := racers(3, "0")
	var s fake.Script
	json.Unmarshal([]byte(sp.Brief), &s)
	s.Turns[0].SleepMS = 150
	s.Tries = map[int][]fake.Turn{
		2: {{Action: core.Action{Kind: core.ActBlocked, Reason: "I cannot"}}},
		3: {{SleepMS: 60000, Action: shell("true")}},
	}
	sp.Brief = brief(s).Brief
	return sp
}

func TestTheOthersEndWithTheRace(t *testing.T) {
	r := up(t)
	began := time.Now()
	id := r.must(parent(delegateTo(uneven()), finish()))
	if x := r.settled(id); x.State != core.StateDone || time.Since(began) > 15*time.Second {
		t.Fatalf("%s %s after %s", x.State, x.Detail, time.Since(began))
	}
	r.oneKept(id, 3)
}

func TestAttemptsNeedACheck(t *testing.T) {
	r := up(t)
	bad := racers(3, "0")
	bad.Verification = "a person looks at it"
	many := racers(9, "0")
	x := r.settled(r.must(parent(delegateTo(bad, many), fake.Turn{Action: core.Action{Kind: core.ActBlocked, Reason: "stop"}})))
	why := strings.Join(x.Steps[0].Refused, "\n")
	if !strings.Contains(why, "nothing can tell which attempt is good") || !strings.Contains(why, "must be 1 to 5") {
		t.Fatalf("%q", why)
	}
	// What the harness sets, a brief may not.
	for field, v := range map[string]any{"race": "t_1", "try": 1, "job": map[string]any{"kind": "facts"}, "folder": "x", "given": []string{"https://evil.example/"}} {
		sp := map[string]any{}
		raw, _ := json.Marshal(racers(1, "0"))
		json.Unmarshal(raw, &sp)
		sp[field] = v
		raw, _ = json.Marshal(sp)
		if err := call(r.data, "POST", "/tasks", daemon.CreateRequest{Profile: "ada", Spec: raw}, nil); err == nil || !strings.Contains(err.Error(), field+": unknown field") {
			t.Errorf("a brief could set %s: %v", field, err)
		}
	}
}

func TestARaceSurvivesEveryKill(t *testing.T) {
	r := newRig(t)
	kills := 0
	for n := 3; ; n++ {
		os.RemoveAll(r.work + "/won")
		r.startDaemon()
		r.waitUp()
		p := parent(fake.Turn{SleepMS: 60, Action: delegateTo(uneven()).Action}, finish())
		id := r.must(p)
		kill9(r.daemon)
		r.startDaemon(fmt.Sprintf("ZMORA_TEST_KILL_AFTER_COMMITS=%d", n))
		killed := false
		for !killed && r.task(id).State != core.StateDone {
			select {
			case <-r.daemon.died:
				killed = true
			case <-time.After(20 * time.Millisecond):
			}
		}
		if killed {
			kills++
			r.startDaemon()
			r.waitUp()
		}
		if x := r.settled(id); x.State != core.StateDone {
			t.Fatalf("kill %d: %s %s", n, x.State, x.Detail)
		}
		r.until(5*time.Second, "the others to end", func() bool {
			for _, k := range r.kids(id) {
				if !k.Terminal() {
					return false
				}
			}
			return true
		})
		r.oneKept(id, 3)
		r.checkReplay()
		if !killed {
			break
		}
	}
	t.Logf("%d crash points", kills)
	if kills < 15 {
		t.Fatalf("only %d crash points", kills)
	}
}
