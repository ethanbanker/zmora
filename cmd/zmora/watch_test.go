package main

import (
	"errors"
	"net/url"
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"zmora/internal/core"
	"zmora/internal/model"
)

// signedIn starts a daemon whose worker tier runs on a Claude login that ends
// after d.
func signedIn(t *testing.T, d time.Duration) (r *rig, login string) {
	r = newFresh(t)
	kill9(r.daemon)
	login = t.TempDir()
	for name, text := range map[string]string{"claude": standIn, "who": "a@x", "until": time.Now().Add(d).UTC().Format(time.RFC3339)} {
		if err := os.WriteFile(login+"/"+name, []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(r.data+"/config.json", mustJSON(model.Config{Claude: login + "/claude", People: []model.Person{{Name: "ada", Owner: true}},
		Providers: []model.Provider{{ID: "plan", Name: "My plan", Kind: "claude-code", Owner: "ada", Account: "a@x", LoginDir: login, Slots: 1}},
		Chains:    map[string]map[string]model.Chain{"ada": {core.TierOrchestrator: {OnFallback: model.Tell, Steps: []model.Step{{Provider: "plan", Model: "m"}}}}}}), 0o600)
	r.startReal()
	return r, login
}

// E2: a sign-in that ends within three days is announced once, with what to do.
func TestExpiringSignInIsAnnouncedOnce(t *testing.T) {
	r, login := signedIn(t, 70*time.Hour)
	r.until(10*time.Second, "a warning", func() bool { return strings.Contains(r.notes(), "The sign-in of My plan expires") })
	if !strings.Contains(r.notes(), "Sign in again with Claude Code") {
		t.Fatal(r.notes())
	}
	kill9(r.daemon)
	r.startReal()
	for range 2 {
		if err := call(r.data, "POST", "/providers/check", nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	if n := r.count("", core.EvAuthExpiring); n != 1 {
		t.Fatalf("announced %d times", n)
	}
	// Signed in again: the new date is far off, and nothing more is said.
	os.WriteFile(login+"/until", []byte(time.Now().Add(700*time.Hour).UTC().Format(time.RFC3339)), 0o600)
	call(r.data, "POST", "/providers/check", nil, nil)
	if n := r.count("", core.EvAuthExpiring); n != 1 {
		t.Fatalf("announced %d times", n)
	}

	r, _ = signedIn(t, 80*time.Hour)
	call(r.data, "POST", "/providers/check", nil, nil)
	if n := r.count("", core.EvAuthExpiring); n != 0 {
		t.Fatal("announced more than three days ahead")
	}
}

// A sign-in that does not say when it ends gets no warning before it does. That
// is said once, and shown where the sign-ins are.
func TestASignInWithoutAnEndIsToldOnce(t *testing.T) {
	r, login := signedIn(t, 700*time.Hour)
	os.WriteFile(login+"/until", nil, 0o600)
	if err := call(r.data, "POST", "/providers/check", nil, nil); err != nil {
		t.Fatal(err)
	}
	r.until(10*time.Second, "a notice", func() bool { return strings.Contains(r.notes(), "It is not known when the sign-in of My plan ends") })
	kill9(r.daemon)
	r.startReal()
	for range 2 {
		call(r.data, "POST", "/providers/check", nil, nil)
	}
	if n := r.count("", core.EvAuthExpiring); n != 1 {
		t.Fatalf("told %d times", n)
	}
	p := r.signInWith("ada")
	for page, want := range map[string]string{"/health": "It is not known when this sign-in ends", "/providers": "it is not known when the sign-in ends"} {
		if got := words(p.get(page)); !strings.Contains(got, want) {
			t.Errorf("%s does not say %q: %s", page, want, got)
		}
	}
	if out := r.cliOK("providers"); !strings.Contains(out, "it is not known when the sign-in ends") {
		t.Error(out)
	}
	if out := doctorSays(t, "--data", r.data, "--web", strings.TrimPrefix(r.webBase(), "http://"), "--hand", r.ad); !strings.Contains(out, "Sign-in My plan: works; it is not known when it ends") {
		t.Error(out)
	}
}

// F2: a heartbeat with nothing to report is on record and says nothing.
func TestHeartbeatSpeaksOnlyWhenNeeded(t *testing.T) {
	r, login := signedIn(t, 700*time.Hour)
	call(r.data, "POST", "/providers/check", nil, nil)
	save := map[string]any{"profile": "ada", "schedule": core.Schedule{Name: "check", Cron: "0 9 * * *", Kind: core.RunsHeartbeat, Enabled: true}}
	var out struct{ ID string }
	if err := call(r.data, "POST", "/schedules", save, &out); err != nil {
		t.Fatal(err)
	}
	p := r.signInWith("ada")
	beat := func(n int) {
		t.Helper()
		p.must("/schedules/" + out.ID + "/run")
		if got := r.count("", core.EvHeartbeat); got != n {
			t.Fatalf("%d heartbeats on record, want %d", got, n)
		}
		time.Sleep(300 * time.Millisecond) // for a notice to go out
	}
	beat(1)
	if n := strings.Count(r.notes(), core.EvHeartbeat); n != 0 {
		t.Fatalf("it had nothing to say: %s", r.notes())
	}
	os.WriteFile(login+"/out", nil, 0o600)
	call(r.data, "POST", "/providers/check", nil, nil)
	beat(2)
	if n := strings.Count(r.notes(), "Needs you: My plan does not work: signed out"); n != 1 {
		t.Fatalf("told %d times: %s", n, r.notes())
	}
	// The same thing is not said again, a new one is, with all that is open.
	beat(3)
	if n := strings.Count(r.notes(), "Needs you: My plan"); n != 1 {
		t.Fatalf("said again: %s", r.notes())
	}
	stuck, err := r.submit(plain("deep", core.Board)) // nobody was chosen for it
	if err != nil {
		t.Fatal(err)
	}
	r.settled(stuck)
	beat(4)
	if n := strings.Count(r.notes(), "Needs you: 1 stopped and waiting for your decision; My plan"); n != 1 {
		t.Fatalf("something new was not said: %s", r.notes())
	}
	beat(5)
	if n := strings.Count(r.notes(), "Needs you: 1 stopped"); n != 1 {
		t.Fatalf("said again: %s", r.notes())
	}
}

// Money that went to a fallback, and a work's own limit nearly used, are each
// said once a day by the heartbeat.
func TestHeartbeatTellsOfMoneyOnceADay(t *testing.T) {
	r := newFresh(t)
	box, paid := newServer(t), newServer(t)
	p := r.signIn()
	p.provider("Box", box.URL, false)
	p.provider("Paid two", paid.URL, true)
	p.must("/budget", "daily_usd", "5")
	p.chain("worker", "tell", "box", "paid-two")
	var out struct{ ID string }
	save := map[string]any{"profile": "ada", "schedule": core.Schedule{Name: "check", Cron: "0 9 * * *", Kind: core.RunsHeartbeat, Enabled: true}}
	if err := call(r.data, "POST", "/schedules", save, &out); err != nil {
		t.Fatal(err)
	}
	beat := func(n int) {
		t.Helper()
		p.must("/schedules/" + out.ID + "/run")
		if got := r.count("", core.EvHeartbeat); got != n {
			t.Fatalf("%d heartbeats on record, want %d", got, n)
		}
		time.Sleep(300 * time.Millisecond) // for a notice to go out
	}
	told := func(what string, want int) {
		t.Helper()
		if n := strings.Count(r.notes(), what); n != want {
			t.Fatalf("%q told %d times, want %d: %s", what, n, want, r.notes())
		}
	}
	run := func() {
		t.Helper()
		if x := r.settled(r.must(plain(core.TierOrchestrator, core.Ephemeral))); x.State != core.StateDone {
			t.Fatalf("%s %s", x.State, x.Detail)
		}
	}
	run()
	beat(1)
	told("fallbacks have cost", 0)
	box.broken.Store(true)
	run()
	beat(2)
	told("fallbacks have cost less than a cent today", 1)
	run() // more is spent the same day
	beat(3)
	told("fallbacks have cost", 1)
	// Two paid calls cost $0.0022; a limit of $0.0025 for the work is most of it.
	p.must("/chains/worker", "on_fallback", "tell", "daily_usd", "0.0025",
		"provider", "box", "model", "small-model", "max_tokens", "", "temperature", "", "price_in", "", "price_out", "",
		"provider", "paid-two", "model", "small-model", "max_tokens", "", "temperature", "", "price_in", "1", "price_out", "1")
	beat(4)
	told("most of today's limit for the everyday work is used", 1)
	beat(5)
	told("most of today's limit", 1)
}

// F4: a schedule starts its task on time, once, also over a restart, and not
// when it is paused. Made in the browser.
func TestScheduleStartsOnTimeAcrossRestarts(t *testing.T) {
	if testing.Short() {
		t.Skip("waits for the clock")
	}
	r, _ := signedIn(t, 700*time.Hour)
	call(r.data, "POST", "/providers/check", nil, nil)
	p := r.signInWith("ada")
	soon := time.Now().UTC().Add(8 * time.Second).Truncate(time.Minute).Add(time.Minute)
	add := func(name, at string) (int, string) {
		return p.post("/schedules", url.Values{"name": {name}, "kind": {"task"}, "days": {"* * *"}, "time": {at}, "zone": {"UTC"},
			"goal": {name}, "brief": {"b"}, "tier": {"worker"}, "output": {"read-only"}, "scope": {"."}, "verification": {"by eye"}})
	}
	if code, page := add("bad", "25:00"); code != 409 || !strings.Contains(words(page), "is not a time") || !strings.Contains(page, `value="25:00"`) {
		t.Fatal(code, words(page))
	}
	for _, name := range []string{"nightly", "paused"} {
		if code, page := add(name, soon.Format("15:04")); code != 200 {
			t.Fatal(code, words(page))
		}
	}
	var all []core.Schedule
	call(r.data, "GET", "/schedules", nil, &all)
	for _, x := range all {
		if x.Name == "paused" {
			p.must("/schedules/"+x.ID+"/enabled", "enabled", "false")
		}
	}
	kill9(r.daemon) // down before it is due, up after
	time.Sleep(time.Until(soon) + time.Second)
	r.startReal()
	tasks := func() (ts []core.Task) { call(r.data, "GET", "/tasks", nil, &ts); return }
	r.until(10*time.Second, "the scheduled task done", func() bool { ts := tasks(); return len(ts) == 1 && ts[0].State == core.StateDone })
	if ts := tasks(); ts[0].Spec.Goal != "nightly" || ts[0].Spec.Lifetime != core.Board {
		t.Fatalf("%+v", ts[0].Spec)
	}
	kill9(r.daemon)
	r.startReal()
	time.Sleep(2 * time.Second)
	if n := len(tasks()); n != 1 {
		t.Fatalf("%d tasks after a second restart", n)
	}
}

// A2: killing the daemon ends the model process it was waiting for too.
func TestKilledDaemonLeavesNoModelProcess(t *testing.T) {
	r, login := signedIn(t, 700*time.Hour)
	script := "#!/bin/sh\n[ \"$1\" = auth ] && exec " + login + "/real \"$@\"\ncase \"$*\" in *--model*) ;; *) exit ;; esac\necho $$ > " + login + "/pid\nexec sleep 60\n"
	if err := errors.Join(os.Rename(login+"/claude", login+"/real"), os.WriteFile(login+"/claude", []byte(script), 0o755)); err != nil {
		t.Fatal(err)
	}
	call(r.data, "POST", "/providers/check", nil, nil)
	r.must(plain(core.TierOrchestrator, core.Board))
	pid := 0
	r.until(10*time.Second, "a call under way", func() bool {
		b, _ := os.ReadFile(login + "/pid")
		pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		return pid > 0
	})
	time.Sleep(time.Second) // it must outlive other threads coming and going
	if syscall.Kill(pid, 0) != nil {
		t.Fatal("it ended while the daemon was alive")
	}
	kill9(r.daemon)
	r.until(3*time.Second, "the model process gone", func() bool { return syscall.Kill(pid, 0) != nil })
}
