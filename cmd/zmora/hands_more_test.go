package main

import (
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"zmora/internal/core"
	"zmora/internal/fake"
)

// What has to hold with several hands, on real processes: nothing runs twice,
// the emergency stop reaches all of them, and each hand's files are its own.

// cutter sits between the daemon and a hand, and can drop the connection at the
// request that starts a call: before it reaches the hand, or after, before the
// answer comes back. It sees TLS records only, so it knows that request by its
// size: the tests make its command long.
type cutter struct {
	ln    net.Listener
	to    string
	mode  atomic.Value // "", "before", "after" or "storm"
	left  atomic.Int32 // starts still to cut
	cuts  atomic.Int32
	storm atomic.Bool
}

const startSize = 900 // bytes of a record; no other request is that large

func newCutter(t *testing.T, to string) *cutter {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	c := &cutter{ln: ln, to: to}
	c.mode.Store("")
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go c.pipe(conn)
		}
	}()
	return c
}

func (c *cutter) addr() string { return c.ln.Addr().String() }

func (c *cutter) set(mode string, n int) { c.mode.Store(mode); c.left.Store(int32(n)) }

// take says whether to cut this start.
func (c *cutter) take() string {
	if m := c.mode.Load().(string); m != "" && c.left.Add(-1) >= 0 {
		return m
	}
	return ""
}

func tlsRecord(r io.Reader) (byte, []byte, error) {
	h := make([]byte, 5)
	if _, err := io.ReadFull(r, h); err != nil {
		return 0, nil, err
	}
	b := make([]byte, 5+(int(h[3])<<8|int(h[4])))
	copy(b, h)
	_, err := io.ReadFull(r, b[5:])
	return h[0], b, err
}

func (c *cutter) pipe(client net.Conn) {
	server, err := net.Dial("tcp", c.to)
	if err != nil {
		client.Close()
		return
	}
	var once sync.Once
	end := func() { once.Do(func() { client.Close(); server.Close() }) }
	defer end()
	limit := int64(-1) // in a storm, bytes until this connection breaks
	if c.storm.Load() && rand.IntN(2) == 0 {
		limit = rand.Int64N(4000)
	}
	var moved atomic.Int64
	over := func(n int) bool { return limit >= 0 && moved.Add(int64(n)) > limit }
	var answer atomic.Bool // a start went through; its answer is to be dropped
	go func() {
		defer end()
		records := 0
		for {
			typ, rec, err := tlsRecord(client)
			if err != nil || over(len(rec)) {
				return
			}
			if typ == 23 { // application data; the first is the end of the handshake
				if records++; records >= 2 && len(rec) > startSize {
					switch c.take() {
					case "before":
						c.cuts.Add(1)
						return
					case "after":
						answer.Store(true)
					}
				}
			}
			if _, err := server.Write(rec); err != nil {
				return
			}
		}
	}()
	for {
		typ, rec, err := tlsRecord(server)
		if err != nil || over(len(rec)) {
			return
		}
		if typ == 23 && answer.Load() {
			c.cuts.Add(1)
			return
		}
		if _, err := client.Write(rec); err != nil {
			return
		}
	}
}

// long is a command whose request is large enough for the cutter to know.
func long(word string) fake.Turn {
	return fake.Turn{Action: shell(fmt.Sprintf("echo %s >> ran; sleep 0.2 # %s", word, strings.Repeat("x", 1500)))}
}

func times(work, word string) int { return strings.Count(ranOn(work), word+"\n") }

func TestACutConnectionRunsNothingTwice(t *testing.T) {
	r := newRig(t)
	r.twoPeopleConfig()
	r.daemonArgs = []string{"--hand-grace", "30s"}
	r.startDaemon()
	r.waitUp()
	f := r.farHand("garage")
	c := newCutter(t, f.addr)
	if out, err := r.cliIn(strings.Replace(f.line(), f.addr, c.addr(), 1)+"\n", "hands", "join", "--as", "ada"); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	task := func(words ...string) core.Task {
		var turns []fake.Turn
		for _, w := range words {
			turns = append(turns, long(w))
		}
		sp := brief(fake.Script{Turns: append(turns, finish("ran"))})
		sp.Output, sp.Hand = "ran", "garage"
		return r.settled(r.as("ada", sp))
	}
	for _, mode := range []string{"before", "after"} {
		c.cuts.Store(0)
		c.set(mode, 2)
		x := task(mode+"1", mode+"2")
		if x.State != core.StateDone || times(f.work, mode+"1") != 1 || times(f.work, mode+"2") != 1 || c.cuts.Load() < 2 {
			t.Fatalf("%s: %s %s, %d cuts, ran: %q", mode, x.State, x.Detail, c.cuts.Load(), ranOn(f.work))
		}
	}
	// Cut anywhere, in the handshake too, in either direction.
	c.set("", 0)
	c.storm.Store(true)
	words := []string{"s1", "s2", "s3", "s4", "s5", "s6"}
	x := task(words...)
	c.storm.Store(false)
	for _, w := range words {
		if n := times(f.work, w); n > 1 || (x.State == core.StateDone && n != 1) {
			t.Fatalf("%s ran %d times; the task is %s: %s", w, n, x.State, x.Detail)
		}
	}
	t.Logf("in the storm the task ended %s", x.State)
	r.checkReplay()
}

// Kill the daemon after every commit while a task runs on another machine.
func TestKillAfterEveryCommitWithAFarHand(t *testing.T) {
	r := newRig(t)
	r.twoPeopleConfig()
	r.startDaemon()
	r.waitUp()
	f := r.farHand("garage")
	r.joined(f)
	kill9(r.daemon)
	const steps = 2
	kills := 0
	for n := 3; ; n++ {
		os.Remove(f.work + "/ran")
		r.startDaemon()
		r.waitUp()
		sp := brief(script(steps, "0.03"))
		sp.Output, sp.Hand = "ran", "garage"
		id := r.as("ada", sp)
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
			r.until(15*time.Second, "done after restart", func() bool { return r.task(id).State == core.StateDone })
		}
		for i := 1; i <= steps; i++ {
			if c := times(f.work, fmt.Sprintf("step%d", i)); c != 1 {
				t.Fatalf("after commit %d: step%d ran %d times", n, i, c)
			}
		}
		if ranOn(r.work) != "" {
			t.Fatal("something ran on the first hand")
		}
		r.checkReplay()
		if !killed {
			break
		}
	}
	if kills < 5*steps {
		t.Fatalf("only %d crash points", kills)
	}
	t.Logf("%d crash points, each recovered with every command run once on the far hand", kills)
}

func TestAFarHandKilledOrSetUpAgain(t *testing.T) {
	r := newRig(t)
	r.twoPeopleConfig()
	r.startDaemon()
	r.waitUp()
	f := r.farHand("garage")
	r.joined(f)
	sp := brief(fake.Script{Turns: []fake.Turn{{Action: shell("echo step1 >> ran; sleep 1")}, finish("ran")}})
	sp.Output, sp.Hand = "ran", "garage"
	id := r.as("ada", sp)
	r.until(10*time.Second, "running there", func() bool { return times(f.work, "step1") == 1 })
	kill9(f.p)
	f.start(r, "garage")
	if x := r.settled(id); x.Reason != core.ReasonMayHaveRun {
		t.Fatalf("%s %s", x.Reason, x.Detail)
	}
	kill9(r.daemon)
	r.startDaemon()
	r.waitUp()
	if rec := r.recovery(); len(rec.Items) != 1 || rec.Items[0].TaskID != id {
		t.Fatalf("%+v", rec)
	}
	time.Sleep(1500 * time.Millisecond)
	if c := times(f.work, "step1"); c != 1 {
		t.Fatalf("ran %d times without a decision", c)
	}
	if err := call(r.data, "POST", "/tasks/"+id+"/resolve", core.Resolved{Decision: core.ResolveRerun, By: "ada"}, nil); err != nil {
		t.Fatal(err)
	}
	r.until(15*time.Second, "done", func() bool { return r.task(id).State == core.StateDone })
	if c := times(f.work, "step1"); c != 2 {
		t.Fatalf("ran %d times, want the one approved rerun", c)
	}

	// Its records are replaced while a command runs: that hand's tasks are asked
	// about, the others go on.
	sp = brief(fake.Script{Turns: []fake.Turn{{Action: shell("echo again >> ran; sleep 2")}, finish("ran")}})
	sp.Output, sp.Hand = "ran", "garage"
	again := r.as("ada", sp)
	r.until(10*time.Second, "running there", func() bool { return times(f.work, "again") == 1 })
	kill9(f.p)
	os.RemoveAll(f.dir + "/calls")
	os.Remove(f.dir + "/ledger-id")
	f.start(r, "garage")
	if x := r.settled(again); x.Reason != core.ReasonMayHaveRun || !strings.Contains(x.Detail, "replaced") {
		t.Fatalf("%s %s", x.Reason, x.Detail)
	}
	r.until(15*time.Second, "noticed", func() bool { return r.handOf("ada", "garage").State == "ledger" })
	here := r.create(script(1, "0"))
	if x := r.settled(here); x.State != core.StateDone || times(r.work, "step1") != 1 {
		t.Fatalf("the first hand: %s %s", x.State, x.Detail)
	}
	r.checkReplay()
}

func TestTheEmergencyStopReachesEveryHand(t *testing.T) {
	r := newRig(t)
	r.twoPeopleConfig()
	r.daemonArgs = []string{"--hand-grace", "60s"}
	r.startDaemon()
	r.waitUp()
	near, away := r.farHand("near"), r.farHand("away")
	r.joined(near)
	r.joined(away)
	ids := map[string]string{}
	for hand, work := range map[string]string{"": r.work, "near": near.work, "away": away.work} {
		sp := brief(fake.Script{Turns: []fake.Turn{{Action: shell("echo begun >> ran; sleep 8; echo end >> ran")}, finish("ran")}})
		sp.Output, sp.Hand = "ran", hand
		ids[work] = r.as("ada", sp)
	}
	for work := range ids {
		r.until(10*time.Second, "running", func() bool { return times(work, "begun") == 1 })
	}
	away.p.cmd.Process.Signal(syscall.SIGSTOP)
	err := call(r.data, "POST", "/halt", core.Halted{By: "ada", Reason: "test"}, nil)
	if err == nil || !strings.Contains(err.Error(), "away") || strings.Contains(err.Error(), "near") {
		t.Fatalf("%v", err)
	}
	if v := r.handOf("ada", "away"); !v.Unstopped {
		t.Fatalf("%+v", v)
	}
	stopped := func(id string) bool {
		x := r.task(id)
		return len(x.Steps) > 0 && x.Steps[0].Call != nil && x.Steps[0].Call.Result != nil && x.Steps[0].Call.Result.State == core.Interrupted
	}
	r.until(5*time.Second, "stopped here and near", func() bool { return stopped(ids[r.work]) && stopped(ids[near.work]) })
	away.p.cmd.Process.Signal(syscall.SIGCONT)
	r.until(5*time.Second, "stopped away once it answers", func() bool { return stopped(ids[away.work]) })
	r.until(5*time.Second, "the stop reached it", func() bool { return !r.handOf("ada", "away").Unstopped })
	time.Sleep(7 * time.Second) // past the end of the commands
	for work := range ids {
		if times(work, "end") != 0 {
			t.Fatalf("a command ran to its end in %s", work)
		}
	}
}

func TestFilesAreReadWhereTheTaskRan(t *testing.T) {
	r := newRig(t)
	r.twoPeopleConfig()
	r.startDaemon()
	r.waitUp()
	f := r.farHand("garage")
	r.joined(f)
	os.WriteFile(r.work+"/only-here", []byte("x"), 0o644)
	sp := brief(fake.Script{Turns: []fake.Turn{finish("only-here"), {Action: shell("echo there > only-here")}, finish("only-here")}})
	sp.Output, sp.Hand = "only-here", "garage"
	x := r.settled(r.as("ada", sp))
	if x.State != core.StateDone || r.count(x.ID, core.EvGateChecked) != 2 { // the first finish was refused
		t.Fatalf("the file of this machine counted for the other: %s, %d checks", x.State, r.count(x.ID, core.EvGateChecked))
	}
	if b, _ := os.ReadFile(f.work + "/only-here"); string(b) != "there\n" {
		t.Fatalf("%q", b)
	}
	// An own copy goes to the workspace of the machine it was made on.
	own := owns("$ grep -q good out.txt", fake.Turn{Action: shell("echo good > out.txt")}, finish("out.txt"))
	own.Hand = "garage"
	if x := r.settled(r.as("ada", own)); x.State != core.StateDone {
		t.Fatalf("%s %s", x.State, x.Detail)
	}
	if b, _ := os.ReadFile(f.work + "/out.txt"); string(b) != "good\n" || r.file("out.txt") != "MISSING" {
		t.Fatalf("there %q, here %q", b, r.file("out.txt"))
	}
}
