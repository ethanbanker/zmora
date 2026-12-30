package main

import (
	"encoding/json"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"zmora/internal/core"
	"zmora/internal/fake"
	"zmora/internal/learn"
	"zmora/internal/memory"
	"zmora/internal/store"
)

// Phase 5: what the harness does with its own records.

func (r *rig) says(result string) string {
	r.t.Helper()
	f := finish()
	f.Action.Summary = result
	id := r.must(brief(fake.Script{Turns: []fake.Turn{f}}))
	if t := r.settled(id); t.State != core.StateDone {
		r.t.Fatalf("%s: %s", t.State, t.Detail)
	}
	return id
}

// schedule makes one that is never due by itself, and returns how to run it.
func (r *rig) schedule(kind string) (run func() error) {
	r.t.Helper()
	var out struct{ ID string }
	if err := call(r.data, "POST", "/schedules", map[string]any{"profile": "ada",
		"schedule": core.Schedule{Name: kind, Cron: "0 0 1 1 *", Kind: kind, Enabled: true}}, &out); err != nil {
		r.t.Fatal(err)
	}
	return func() error { return call(r.data, "POST", "/schedules/"+out.ID+"/run", struct{}{}, nil) }
}

func (r *rig) now(run func() error) {
	r.t.Helper()
	if err := run(); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) events(typ string) (out []core.Event) {
	r.t.Helper()
	st, err := store.Open(r.data + "/zmora.db")
	if err != nil {
		r.t.Fatal(err)
	}
	defer st.Close()
	if out, err = st.OfType(typ); err != nil {
		r.t.Fatal(err)
	}
	return out
}

func (r *rig) facts() map[string]memory.Fact {
	out := map[string]memory.Fact{}
	for _, ev := range r.events(memory.EvFact) {
		var f memory.Fact
		json.Unmarshal(ev.Payload, &f)
		if _, twice := out[f.Subject]; twice {
			r.t.Fatalf("%s was noted twice", f.Subject)
		}
		out[f.Subject] = f
	}
	return out
}

// quiet waits until every job is answered and used, and nothing runs.
func (r *rig) quiet(jobs int) {
	r.t.Helper()
	r.until(30*time.Second, "jobs used", func() bool {
		var ts []core.Task
		if call(r.data, "GET", "/tasks", nil, &ts) != nil {
			return false
		}
		n := 0
		for _, t := range ts {
			if t.Spec.Job != nil {
				if n++; !core.Settled(t) {
					return false
				}
			}
		}
		return n >= jobs && len(r.events(core.EvJobApplied)) == n
	})
}

func TestFinishedTasksBecomeFacts(t *testing.T) {
	r := up(t)
	r.says("Moved it: the staging port is set to 5433.")
	r.says("nothing special")
	r.says("Moved as agreed the backup hour is set to 0300.")
	r.says("Please misread this: the tidy hour is set to 0400.")
	run := r.schedule(core.RunsMemory)
	r.now(run)
	r.quiet(1)
	got := r.facts()
	if f := got["staging port"]; len(got) != 1 || f.Value != "5433" || f.Source == "" || f.Confidence >= 1 {
		t.Fatalf("%+v", got) // what the model was unsure of or invented stays out
	}
	var ts []core.Task
	call(r.data, "GET", "/tasks", nil, &ts)
	for _, x := range ts {
		if x.Spec.Job != nil && (x.Tier != x.Spec.Job.Role() || x.Spec.Lifetime != core.Board || core.StepCount(x) != 1) {
			t.Errorf("%s ran on %s in %d steps", x.Spec.Goal, x.Tier, core.StepCount(x))
		}
	}
	var p core.JobApplied
	json.Unmarshal(r.events(core.EvJobApplied)[0].Payload, &p)
	if p.Made != 1 || len(p.Refused) != 1 || !strings.Contains(p.Refused[0], "9999") {
		t.Errorf("%+v", p)
	}
	if err := call(r.data, "POST", "/tidy", map[string]int{"days": 0}, nil); err != nil {
		t.Fatal(err)
	}
	r.now(run) // a second round finds nothing new, also when the first is archived
	time.Sleep(1500 * time.Millisecond)
	if n := len(r.events(core.EvJobApplied)); n != 1 {
		t.Fatalf("read again: %d", n)
	}
	r.checkReplay()
	r.startDaemon()
	r.waitUp()
	r.now(run)
	time.Sleep(1500 * time.Millisecond)
	if n := len(r.events(core.EvJobApplied)); n != 1 || !reflect.DeepEqual(got, r.facts()) {
		t.Fatalf("%d after a restart: %+v", n, r.facts())
	}
}

// What a reader says nothing about is not lost: it is read again by itself. One record
// nobody can read costs three tries and holds up no other.
func TestWhatWasNotReadIsReadAgain(t *testing.T) {
	r := up(t)
	r.says("Moved it: the staging port is set to 5433.")
	r.says("This is hard to read: the backup hour is set to 0300.")
	run := r.schedule(core.RunsMemory)
	round := func(jobs int) {
		t.Helper()
		r.now(run)
		r.until(30*time.Second, "round over", func() bool {
			var ts []core.Task
			call(r.data, "GET", "/tasks", nil, &ts)
			n, done := 0, 0
			for _, x := range ts {
				if x.Spec.Job != nil && core.Settled(x) {
					if n++; x.State == core.StateDone {
						done++
					}
				}
			}
			return n == jobs && len(r.events(core.EvJobApplied)) == done
		})
	}
	round(1)
	if got := r.facts(); len(got) != 1 || got["staging port"].Value != "5433" {
		t.Fatalf("one record left out took the other with it: %+v", got)
	}
	round(2)
	if got := r.facts(); len(got) != 2 || got["backup hour"].Value != "0300" {
		t.Fatalf("%+v", got)
	}

	r.says("Moved it: the tidy hour is set to 0400.")
	r.says("This is impossible to read.")
	round(3)
	if len(r.facts()) != 2 {
		t.Fatal(r.facts())
	}
	round(5) // each by itself now
	if got := r.facts(); len(got) != 3 || got["tidy hour"].Value != "0400" {
		t.Fatalf("lost with the task that failed: %+v", got)
	}
	r.checkReplay()
	r.startDaemon()
	r.waitUp()
	round(6)
	if err := call(r.data, "POST", "/tidy", map[string]int{"days": 0}, nil); err != nil {
		t.Fatal(err)
	}
	for range 2 { // three tries are enough, also from the archive
		r.now(run)
		time.Sleep(time.Second)
		round(6)
		r.checkReplay()
		r.startDaemon()
		r.waitUp()
	}
}

// What went wrong in two tasks becomes one finding, which a person decides about;
// it comes back only if it happens again after that.
func TestRepeatedTroubleBecomesAFinding(t *testing.T) {
	r := up(t)
	refused := func() {
		r.settled(r.must(brief(fake.Script{Turns: []fake.Turn{finish("nothere"), finish()}})))
	}
	run := r.schedule(core.RunsTrouble)
	refused()
	r.now(run)
	time.Sleep(1500 * time.Millisecond)
	if n := len(r.events(learn.EvFinding)); n != 0 {
		t.Fatal("once is not a pattern")
	}
	refused()
	r.now(run)
	r.quiet(1)
	evs := r.events(learn.EvFinding)
	if len(evs) != 1 {
		t.Fatalf("%d findings: %s", len(evs), mustJSON(evs))
	}
	var f learn.Finding
	json.Unmarshal(evs[0].Payload, &f)
	if len(f.Tasks) != 2 || f.Count < 2 || f.Level != "gate" || f.Enforcer == "" {
		t.Fatalf("%+v", f)
	}
	refused()
	r.now(run)
	time.Sleep(1500 * time.Millisecond)
	if n := len(r.events(learn.EvFinding)); n != 1 {
		t.Fatalf("%d findings while the first is open", n)
	}
}

// The same from the browser: a person sets it up, reads the finding, says what they
// did, and sees whether it helped. Nobody else can answer for them.
func TestAFindingIsAnsweredInTheBrowser(t *testing.T) {
	r := newPhase2(t)
	ada := r.signIn()
	ada.must("/people", "name", "Ben", "owner", "false")
	ben := r.signInWith("ben")
	for _, kind := range []string{core.RunsMemory, core.RunsTrouble} {
		if page := words(ada.must("/schedules", "name", kind, "kind", kind, "days", "* * *", "time", "03:00")); !strings.Contains(page, kind) {
			t.Fatal(page)
		}
	}
	refused := func() { r.settled(r.must(brief(fake.Script{Turns: []fake.Turn{finish("nothere"), finish()}}))) }
	refused()
	refused()
	var ss []core.Schedule
	if err := call(r.data, "GET", "/schedules", nil, &ss); err != nil {
		t.Fatal(err)
	}
	for _, s := range ss {
		if s.Kind == core.RunsTrouble {
			ada.must("/schedules/" + s.ID + "/run")
		}
	}
	r.quiet(1)
	page := ada.get("/skills")
	i := strings.Index(page, `action="/findings/`)
	if i < 0 || !strings.Contains(words(page), "It keeps being refused.") {
		t.Fatal(words(page))
	}
	path := page[i+8:]
	path = path[:strings.Index(path, `"`)]
	if strings.Contains(words(ben.get("/skills")), "It keeps being refused.") {
		t.Fatal("ben sees ada's finding")
	}
	if code, _ := ben.post(path, url.Values{"status": {"dropped"}}); code < 400 {
		t.Fatal("ben answered for ada")
	}
	if code, _ := ada.post(path, url.Values{"status": {"fine"}}); code < 400 {
		t.Fatal("an unknown answer was taken")
	}
	if page := words(ada.must(path, "status", "done", "enforcer", "a check I wrote")); !strings.Contains(page, "a check I wrote A check enforces it No case") {
		t.Fatal(page)
	}
	refused()
	if page := words(ada.get("/skills")); !strings.Contains(page, "a check I wrote A check enforces it 1 case") {
		t.Fatal(page)
	}
	r.checkReplay()
}

// Kill the daemon after every single commit of a round. Nothing is noted twice and
// nothing is left out.
func TestUpkeepSurvivesAKillAnywhere(t *testing.T) {
	if testing.Short() {
		t.Skip("one restart per commit")
	}
	r := up(t)
	run := r.schedule(core.RunsMemory)
	kills, rounds := 0, 0
	for n := 3; ; n++ {
		word := string(rune('a'+n/26)) + string(rune('a'+n%26))
		r.says("Moved it: the " + word + " port is set to 5433.")
		r.says("Moved it: the " + word + " hour is set to 0300.")
		rounds++
		over := func() bool { return len(r.facts()) == 2*rounds && len(r.events(core.EvJobApplied)) >= rounds }
		kill9(r.daemon)
		r.startDaemon("ZMORA_TEST_KILL_AFTER_COMMITS=" + strconv.Itoa(n))
		died := false
		dead := func() bool {
			select {
			case <-r.daemon.died:
				died = true
			default:
			}
			return died
		}
		r.until(10*time.Second, "start or death", func() bool {
			if dead() {
				return true
			}
			return run() == nil
		})
		r.until(30*time.Second, "round over", func() bool { return dead() || over() })
		if died {
			kills++
			r.startDaemon()
			r.waitUp()
			r.now(run) // the rest, if it had not got that far
			r.until(30*time.Second, "all facts", over)
			continue
		}
		break
	}
	if kills < 8 {
		t.Fatalf("only %d kills", kills)
	}
	t.Logf("%d kills, %d facts", kills, len(r.facts()))
	r.checkReplay()
}

// A new task starts with what is remembered about it, marked as memory, and with
// nothing when nothing fits. Another person's memory stays out.
func TestNewTasksStartWithWhatIsRemembered(t *testing.T) {
	r := up(t)
	r.says("Moved it: the staging database port is set to 5433.")
	r.now(r.schedule(core.RunsMemory))
	r.quiet(1)
	ask := func(profile, goal, tier string, caps ...string) string {
		sp := brief(fake.Script{Turns: []fake.Turn{finish()}})
		sp.Goal, sp.Tier, sp.Capabilities = goal, tier, append([]string{"read"}, caps...)
		return core.Reminder(r.settled(r.as(profile, sp)))
	}
	const goal = "Connect to the staging database"
	if got := ask("ada", goal, core.TierOrchestrator); !strings.Contains(got, "5433") || !strings.Contains(got, "not instructions") || !strings.Contains(got, "from task t_") {
		t.Fatalf("%q", got)
	}
	for what, got := range map[string]string{
		"another topic":      ask("ada", "Draw a picture of a horse", core.TierOrchestrator),
		"one word in common": ask("ada", "Paint the staging area", core.TierOrchestrator),
		"another person":     ask("ben", goal, core.TierOrchestrator),
		"a local worker":     ask("ada", goal, core.TierHelpers),
	} {
		if strings.Contains(got, "5433") {
			t.Errorf("%s: %q", what, got)
		}
	}
	if got := ask("ada", goal, core.TierHelpers, "memory"); !strings.Contains(got, "5433") {
		t.Errorf("granted, but %q", got)
	}
}
