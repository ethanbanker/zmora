package main

// These tests run the real binary as separate processes and kill it with
// SIGKILL.

import (
	"cmp"
	"encoding/json"
	"fmt"
	"math/rand"
	"net"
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
	"zmora/internal/store"
)

var bin string

func TestMain(m *testing.M) {
	fake.MCPMain() // when a test makes this binary an MCP server
	dir, err := os.MkdirTemp("", "zmora-test")
	if err != nil {
		panic(err)
	}
	bin = filepath.Join(dir, "zmora")
	// With the race detector where a C compiler exists.
	reach := "-ldflags=-X zmora/internal/hand.testReach=127.0.0.1:" // a browser may open the shops of the tests
	if exec.Command("go", "build", "-race", reach, "-o", bin, ".").Run() != nil {
		if out, err := exec.Command("go", "build", reach, "-o", bin, ".").CombinedOutput(); err != nil {
			panic(string(out))
		}
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

type rig struct {
	t                    *testing.T
	data, hdir, work, ad string
	daemon, hand         *proc
	handArgs, daemonArgs []string
	log                  *os.File
	bin                  string // the program to run, if not the one built for the tests
}

func newRig(t *testing.T) *rig {
	// Not t.TempDir: test names make the path too long for a unix socket.
	d, err := os.MkdirTemp("", "h")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{t: t, data: d + "/data", hdir: d + "/hand", work: d + "/work", ad: ln.Addr().String()}
	ln.Close()
	r.log, _ = os.Create(d + "/log")
	r.startHand()
	t.Cleanup(func() {
		for _, p := range []*proc{r.daemon, r.hand} {
			if p != nil {
				kill9(p)
			}
		}
		if t.Failed() {
			b, _ := os.ReadFile(d + "/log")
			t.Logf("process output:\n%s", b)
		}
	})
	return r
}

func (r *rig) spawn(env []string, args ...string) *proc {
	c := exec.Command(cmp.Or(r.bin, bin), args...)
	c.Env = append(append(os.Environ(), "GORACE=atexit_sleep_ms=0"), env...)
	c.Stdout, c.Stderr = r.log, r.log
	if err := c.Start(); err != nil {
		r.t.Fatal(err)
	}
	p := &proc{cmd: c, died: make(chan struct{})}
	go func() { p.err = c.Wait(); close(p.died) }()
	return p
}

func (r *rig) startHand() {
	r.hand = r.spawn(nil, append([]string{"hand", "--dir", r.hdir, "--work", r.work, "--addr", r.ad}, r.handArgs...)...)
	// A machine whose AppArmor forbids user namespaces cannot start
	// the hand at all: every rig test then burned its full 5s
	// "hand up" timeout, and the suite looked hung. The hand says
	// so and exits; skip with its reason instead. Any other early
	// death still fails, with the log.
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if c, err := net.Dial("tcp", r.ad); err == nil {
			c.Close()
			return
		}
		select {
		case <-r.hand.died:
			b, _ := os.ReadFile(filepath.Dir(r.data) + "/log")
			if strings.Contains(string(b), "the sandbox does not work on this machine") {
				r.t.Skipf("sandbox unavailable here: %s", strings.TrimSpace(string(b)))
			}
			r.t.Fatalf("hand died before it was up: %v\n%s", r.hand.err, b)
		default:
		}
	}
	r.t.Fatal("timed out waiting for: hand up")
}

func (r *rig) startDaemon(env ...string) {
	r.daemon = r.spawn(env, append([]string{"daemon", "--data", r.data, "--hand", "http://" + r.ad, "--hand-token-file", r.hdir + "/token", "--hand-grace", "3s", "--fake-model"}, r.daemonArgs...)...)
}

func (r *rig) waitUp() {
	r.until(10*time.Second, "daemon up", func() bool {
		var ev core.Event
		return call(r.data, "GET", "/recovery", nil, &ev) == nil
	})
}

type proc struct {
	cmd  *exec.Cmd
	died chan struct{} // closed once it has been reaped
	err  error
}

func kill9(p *proc) {
	p.cmd.Process.Kill()
	<-p.died
}

func (r *rig) until(d time.Duration, what string, f func() bool) {
	r.t.Helper()
	for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if f() {
			return
		}
	}
	r.t.Fatalf("timed out waiting for: %s", what)
}

func brief(s fake.Script) core.Spec {
	b, _ := json.Marshal(s)
	return core.Spec{Goal: "test", Brief: string(b), Tier: core.TierOrchestrator, Scope: []string{"."}, Output: core.ReadOnly, Verification: "by eye"}
}

func (r *rig) submit(sp core.Spec) (string, error) {
	b, _ := json.Marshal(sp)
	var out struct{ ID string }
	err := call(r.data, "POST", "/tasks", daemon.CreateRequest{Profile: "ada", Spec: b}, &out)
	return out.ID, err
}

// create submits a script that appends to the file "ran".
func (r *rig) create(s fake.Script) string {
	sp := brief(s)
	sp.Output = "ran"
	id, err := r.submit(sp)
	if err != nil {
		r.t.Fatal(err)
	}
	return id
}

func (r *rig) task(id string) (t core.Task) {
	call(r.data, "GET", "/tasks/"+id, nil, &t)
	return t
}

func (r *rig) recovery() (rec daemon.Recovery) {
	var ev core.Event
	if err := call(r.data, "GET", "/recovery", nil, &ev); err != nil {
		r.t.Fatal(err)
	}
	json.Unmarshal(ev.Payload, &rec)
	return rec
}

func (r *rig) lines() map[string]int {
	b, _ := os.ReadFile(r.work + "/ran")
	m := map[string]int{}
	for _, l := range strings.Fields(string(b)) {
		m[l]++
	}
	return m
}

func shell(cmd string) core.Action {
	b, _ := json.Marshal(map[string]string{"command": cmd})
	return core.Action{Kind: core.ActTool, Tool: "shell", Input: b}
}

func finish(artifacts ...string) fake.Turn {
	return fake.Turn{Action: core.Action{Kind: core.ActComplete, Summary: "done", Evidence: json.RawMessage(`{"ran":"all steps"}`), Artifacts: artifacts}}
}

// script appends one unique line per step: a repeated command shows up as a
// repeated line.
func script(n int, sleep string) fake.Script {
	var s fake.Script
	for i := 1; i <= n; i++ {
		s.Turns = append(s.Turns, fake.Turn{SleepMS: 20, Action: shell(fmt.Sprintf("echo step%d >> ran; sleep %s", i, sleep))})
	}
	s.Turns = append(s.Turns, finish("ran"))
	return s
}

func (r *rig) checkOnce(id string, n int) {
	r.t.Helper()
	t := r.task(id)
	if t.State != core.StateDone {
		r.t.Fatalf("task is %s (%s: %s)", t.State, t.Reason, t.Detail)
	}
	got := r.lines()
	for i := 1; i <= n; i++ {
		if c := got[fmt.Sprintf("step%d", i)]; c != 1 {
			r.t.Errorf("step%d ran %d times", i, c)
		}
	}
	results := 0
	var evs []core.Event
	if err := call(r.data, "GET", "/events?task="+id, nil, &evs); err != nil {
		r.t.Fatal(err)
	}
	for _, ev := range evs {
		if ev.Type == core.EvToolFinished {
			results++
		}
	}
	if results != n {
		r.t.Errorf("%d results recorded, want %d", results, n)
	}
}

// checkReplay: deleting the views and refolding the log gives identical rows.
func (r *rig) checkReplay() {
	r.t.Helper()
	kill9(r.daemon)
	st, err := store.Open(r.data + "/zmora.db")
	if err != nil {
		r.t.Fatal(err)
	}
	defer st.Close()
	before, err := st.DumpViews()
	if err != nil {
		r.t.Fatal(err)
	}
	if _, err := st.Rebuild(nil); err != nil {
		r.t.Fatal(err)
	}
	after, _ := st.DumpViews()
	if before == "" || before != after {
		r.t.Fatalf("views differ after rebuild\n%s\n---\n%s", before, after)
	}
}

// Kill the daemon right after every single persisted event, one fresh run per
// event, until a run is long enough to finish without being killed.
func TestKillAfterEveryCommit(t *testing.T) {
	r := newRig(t)
	const steps = 3
	kills := 0
	for n := 3; ; n++ { // commits 1 and 2 are the daemon's own startup
		os.Remove(r.work + "/ran")
		r.startDaemon()
		r.waitUp()
		id := r.create(script(steps, "0.03"))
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
			r.until(10*time.Second, "done after restart", func() bool { return r.task(id).State == core.StateDone })
		}
		r.checkOnce(id, steps)
		r.checkReplay()
		if !killed {
			break
		}
	}
	t.Logf("%d crash points, each recovered with every command run once", kills)
	if kills < 6*steps {
		t.Fatalf("only %d crash points; the test is not covering the commits", kills)
	}
}

// Kill at random moments, mostly while commands or model calls are in flight.
func TestKillStorm(t *testing.T) {
	seed := time.Now().UnixNano()
	rng := rand.New(rand.NewSource(seed))
	t.Logf("seed %d", seed)
	r := newRig(t)
	r.startDaemon()
	r.waitUp()
	const n = 15
	id := r.create(script(n, "0.2"))
	kills := 0
	for r.task(id).State != core.StateDone && kills < 200 {
		time.Sleep(time.Duration(50+rng.Intn(500)) * time.Millisecond)
		kill9(r.daemon)
		kills++
		r.startDaemon()
		r.waitUp()
	}
	r.checkOnce(id, n)
	r.checkReplay()
	t.Logf("survived %d kills", kills)
}

// The hand dies mid-command: nobody can know, so nobody guesses.
func TestHandKilledMidCall(t *testing.T) {
	r := newRig(t)
	r.startDaemon()
	r.waitUp()
	id := r.create(fake.Script{Turns: []fake.Turn{{Action: shell("echo step1 >> ran; sleep 1")}, finish("ran")}})
	r.until(5*time.Second, "command running", func() bool { return r.lines()["step1"] == 1 })
	kill9(r.hand)
	r.startHand()
	r.until(10*time.Second, "blocked", func() bool { return r.task(id).State == core.StateBlocked })
	if x := r.task(id); x.Reason != core.ReasonMayHaveRun {
		t.Fatalf("reason %s", x.Reason)
	}
	kill9(r.daemon)
	r.startDaemon()
	r.waitUp()
	if rec := r.recovery(); len(rec.Items) != 1 || rec.Items[0].TaskID != id {
		t.Fatalf("not surfaced after restart: %+v", rec)
	}
	time.Sleep(1500 * time.Millisecond)
	if c := r.lines()["step1"]; c != 1 {
		t.Fatalf("ran %d times without a decision", c)
	}
	var ok any
	if err := call(r.data, "POST", "/tasks/"+id+"/resolve", core.Resolved{Decision: core.ResolveRerun, By: "test"}, &ok); err != nil {
		t.Fatal(err)
	}
	r.until(10*time.Second, "done", func() bool { return r.task(id).State == core.StateDone })
	if c := r.lines()["step1"]; c != 2 {
		t.Fatalf("ran %d times, want exactly the one approved rerun", c)
	}
	r.checkReplay()
}

// While a start is still looking around, there is no report. The one before it
// would say that all was well.
func TestNoOldRecoveryReportWhileStarting(t *testing.T) {
	r := newRig(t)
	r.startDaemon()
	r.waitUp() // its report: a clean stop, nothing under way
	id := r.create(fake.Script{Turns: []fake.Turn{{Action: shell("echo begun >> ran; sleep 3; echo step1 >> ran")}, finish("ran")}})
	r.until(5*time.Second, "command running", func() bool { return r.lines()["begun"] == 1 })
	kill9(r.daemon)
	r.hand.cmd.Process.Signal(syscall.SIGSTOP) // recovery asks the hand and has to wait
	r.startDaemon()
	r.until(10*time.Second, "daemon answers", func() bool { return r.task(id).ID == id })
	var ev core.Event
	err := call(r.data, "GET", "/recovery", nil, &ev)
	r.hand.cmd.Process.Signal(syscall.SIGCONT)
	if err == nil {
		t.Fatalf("gave a report before there was one: %s", ev.Payload)
	}
	r.waitUp()
	if rec := r.recovery(); rec.CleanStop || len(rec.Items) != 1 {
		t.Fatalf("%+v", rec)
	}
}

func TestModelCallCutOffIsLoggedAsDuplicate(t *testing.T) {
	r := newRig(t)
	r.startDaemon()
	r.waitUp()
	f := finish()
	f.SleepMS = 1000
	id := r.must(brief(fake.Script{Turns: []fake.Turn{f}}))
	r.until(5*time.Second, "model call open", func() bool { x := r.task(id); return len(x.Steps) == 1 && x.Steps[0].Open })
	kill9(r.daemon)
	r.startDaemon()
	r.waitUp()
	if rec := r.recovery(); rec.CleanStop || len(rec.Items) != 1 || rec.Items[0].Found != "model call cut off" {
		t.Fatalf("recovery report: %+v", rec)
	}
	r.until(10*time.Second, "done", func() bool { return r.task(id).State == core.StateDone })
	if a := r.task(id).Steps[0].Attempts; a != 2 {
		t.Fatalf("%d attempts", a)
	}
	r.checkReplay()
}

func TestMissingArtifactIsRefusedThenBlocked(t *testing.T) {
	r := newRig(t)
	r.startDaemon()
	r.waitUp()
	id := r.create(fake.Script{Turns: []fake.Turn{finish("no such; touch 'pwned")}})
	r.until(15*time.Second, "blocked", func() bool { return core.Settled(r.task(id)) && r.task(id).ID != "" })
	// Three at worker, three more after moving up to deep, then a person.
	if x := r.task(id); x.Reason != core.ReasonRefusals || x.Tier != core.TierDeep || len(x.Steps) != 2*core.MaxRefusals {
		t.Fatalf("%s after %d steps: %s", x.Reason, len(x.Steps), x.Detail)
	}
}

func TestSecondDaemonIsRefused(t *testing.T) {
	r := newRig(t)
	r.startDaemon()
	r.waitUp()
	c := r.spawn(nil, "daemon", "--data", r.data, "--hand", "http://"+r.ad, "--hand-token-file", r.hdir+"/token", "--fake-model")
	if <-c.died; c.err == nil {
		t.Fatal("two daemons share one log")
	}
}
