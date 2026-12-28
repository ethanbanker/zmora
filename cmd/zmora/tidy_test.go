package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"zmora/internal/core"
	"zmora/internal/daemon"
	"zmora/internal/fake"
	"zmora/internal/learn"
	"zmora/internal/store"
)

// What anybody can ask about old work has to have the same answer after its steps
// left the log.
type answers struct {
	Tasks   map[string]string
	Events  map[string]string
	Costs   []store.CostRow
	Signals []learn.Signal
	Shared  daemon.SharedWork
}

func (r *rig) ask() (a answers) {
	r.t.Helper()
	a.Tasks, a.Events = map[string]string{}, map[string]string{}
	var ts []core.Task
	if err := call(r.data, "GET", "/tasks", nil, &ts); err != nil {
		r.t.Fatal(err)
	}
	for _, t := range ts {
		n, doubt, why := core.StepCount(t), core.Unconfirmed(t), core.Active(t)
		t.Steps, t.AttemptStart, t.Tools, t.Ask, t.Archive, t.PastSteps, t.PastDoubt = nil, 0, nil, nil, nil, 0, ""
		b, _ := json.Marshal(t)
		a.Tasks[t.ID] = fmt.Sprint(n, doubt, why, string(b))
		var evs []core.Event
		if err := call(r.data, "GET", "/events?task="+t.ID, nil, &evs); err != nil {
			r.t.Fatal(err)
		}
		b, _ = json.Marshal(evs)
		a.Events[t.ID] = string(b)
	}
	a.Costs = r.costs()
	if err := call(r.data, "GET", "/costs/shared", nil, &a.Shared); err != nil {
		r.t.Fatal(err)
	}
	if len(a.Shared.Tasks) != 1 || a.Shared.Tasks[0].Helpers != 2 || a.Shared.Tasks[0].Rounds != 2 {
		r.t.Fatalf("%+v", a.Shared)
	}
	st, err := store.Open(r.data + "/zmora.db")
	if err != nil {
		r.t.Fatal(err)
	}
	defer st.Close()
	evs, err := st.Events("", 0, 0)
	if err != nil {
		r.t.Fatal(err)
	}
	s := learn.NewState()
	for _, ev := range evs {
		s.Apply(ev)
	}
	a.Signals = s.Signals("ada", "", 1)
	return a
}

func (r *rig) same(when string, was, is answers) {
	r.t.Helper()
	if !reflect.DeepEqual(was, is) {
		x, _ := json.MarshalIndent(was, "", " ")
		y, _ := json.MarshalIndent(is, "", " ")
		r.t.Fatalf("%s: the answers changed\n%s\n---\n%s", when, x, y)
	}
}

// past makes some work of every kind that ended, and one task that has not.
func (r *rig) past() (open string) {
	r.t.Helper()
	r.settled(r.create(script(3, "0")))
	r.settled(r.create(fake.Script{Turns: []fake.Turn{{Action: shell("seq 1 5000")}, finish()}})) // too long for the log
	r.settled(r.must(parent(delegateTo(writes("a", "0"), writes("b", "0")), finish())))
	r.settled(r.create(fake.Script{Turns: []fake.Turn{finish("nothere"), finish()}})) // refused once
	kill := r.create(script(2, "0"))
	r.settled(kill)
	bad := r.create(fake.Script{Turns: []fake.Turn{finish("nothere"), finish("nothere"), finish("nothere"), finish("nothere"), finish("nothere"), finish("nothere"), finish("nothere"), finish("nothere")}})
	if r.settled(bad); !r.task(bad).Terminal() {
		if err := call(r.data, "POST", "/tasks/"+bad+"/resolve", core.Resolved{Decision: core.ResolveFail, By: "ada"}, nil); err != nil {
			r.t.Fatal(err)
		}
	}
	open = r.create(fake.Script{Turns: []fake.Turn{finish("nothere"), finish("nothere"), finish("nothere"), finish("nothere"), finish("nothere"), finish("nothere"), finish("nothere"), finish("nothere")}})
	if r.settled(open).Terminal() {
		r.t.Fatal("this one should wait for a person")
	}
	return open
}

func TestTidyChangesNoAnswer(t *testing.T) {
	r := up(t)
	open := r.past()
	was := r.ask()
	if len(was.Signals) == 0 || len(was.Costs) == 0 {
		t.Fatal("nothing to compare")
	}
	time.Sleep(1100 * time.Millisecond) // days are cut at whole seconds
	var rep core.Tidied
	if err := call(r.data, "POST", "/tidy", map[string]int{"days": 0}, &rep); err != nil {
		t.Fatal(err)
	}
	if rep.Tasks != len(was.Tasks)-1 || rep.Outputs != 1 || rep.File == "" {
		t.Fatalf("%+v of %d tasks", rep, len(was.Tasks))
	}
	r.same("after archiving", was, r.ask())
	st, _ := store.Open(r.data + "/zmora.db")
	left, _ := st.Events("", 0, 0)
	st.Close()
	for _, ev := range left {
		if ev.TaskID != "" && ev.TaskID != open && ev.Type != core.EvTaskCompacted {
			t.Fatalf("%s of %s is still in the log", ev.Type, ev.TaskID)
		}
	}
	if got, _ := filepath.Glob(r.data + "/artifacts/*"); len(got) != 0 {
		t.Fatal("outputs left behind: ", got)
	}
	if got, _ := filepath.Glob(r.data + "/archive/outputs/*.gz"); len(got) != 1 {
		t.Fatal(got)
	}
	r.checkReplay() // kills it

	r.startDaemon()
	r.waitUp()
	r.same("after a restart", was, r.ask())
	kill9(r.daemon)
	for _, s := range []string{"", "-wal", "-shm"} {
		os.Remove(r.data + "/memory.db" + s)
	}
	r.startDaemon()
	r.waitUp()
	r.same("after the memory index was lost", was, r.ask())
	// A second round has nothing left to do and life goes on.
	if err := call(r.data, "POST", "/tidy", map[string]int{"days": 0}, &rep); err != nil || rep.Tasks != 0 {
		t.Fatal(err, rep)
	}
	id := r.create(script(2, "0"))
	if x := r.settled(id); x.State != core.StateDone {
		t.Fatalf("%+v", x)
	}
}

// Kill the daemon after each write of a round. Whatever is left has to give the
// same answers, and the next round finishes the rest.
func TestTidySurvivesEveryKill(t *testing.T) {
	r := up(t)
	r.past()
	was := r.ask()
	time.Sleep(1100 * time.Millisecond)
	kills := 0
	for n := 1; ; n++ {
		kill9(r.daemon)
		// Startup makes a few commits first; count past them.
		r.startDaemon(fmt.Sprintf("ZMORA_TEST_KILL_AFTER_COMMITS=%d", n))
		dead := func() bool {
			select {
			case <-r.daemon.died:
				return true
			default:
				return false
			}
		}
		var ev core.Event
		r.until(10*time.Second, "up or dead", func() bool { return dead() || call(r.data, "GET", "/recovery", nil, &ev) == nil })
		if !dead() {
			var rep core.Tidied
			err := call(r.data, "POST", "/tidy", map[string]int{"days": 0}, &rep)
			if err == nil {
				break
			}
			r.until(5*time.Second, "dead", dead)
			kills++
		}
		r.startDaemon()
		r.waitUp()
		r.same(fmt.Sprint("killed after commit ", n), was, r.ask())
	}
	r.same("at the end", was, r.ask())
	if kills < 2 {
		t.Fatalf("only %d kills hit a round", kills)
	}
	if fs, _ := filepath.Glob(r.data + "/archive/log-*"); len(fs) == 0 || strings.Contains(fmt.Sprint(fs), ".part") {
		t.Fatal(fs)
	}
}

// If the archive cannot be written, nothing leaves the log.
func TestTidyWithoutRoomRemovesNothing(t *testing.T) {
	r := up(t)
	r.past()
	was := r.ask()
	time.Sleep(1100 * time.Millisecond)
	if err := os.WriteFile(r.data+"/archive", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := call(r.data, "POST", "/tidy", map[string]int{"days": 0}, nil); err == nil {
		t.Fatal("it claims to have worked")
	}
	r.same("after a failed round", was, r.ask())
}
