package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"zmora/internal/core"
	"zmora/internal/daemon"
	"zmora/internal/fake"
)

// What a running command printed so far: on its task's page, for a key and on the
// command line, and nowhere in the log.

// nasty prints forty lines, then what could take over a page or a terminal.
const nasty = `printf 'line %s\n' $(seq 1 40); printf '\033[2J\033]0;owned\007<script>alert(1)</script>\342\200\256evil\n'`

func running(cmd string) core.Spec {
	return brief(fake.Script{Turns: []fake.Turn{{Action: shell(cmd)}, finish()}})
}

// shows waits until the task's page has live output with want in it.
func (p *person) shows(id, want string) string {
	p.r.t.Helper()
	var page string
	p.r.until(20*time.Second, "live output with "+want, func() bool {
		page = p.get("/tasks/" + id)
		return strings.Contains(page, "tail-text") && strings.Contains(page, want)
	})
	return page
}

func TestARunningCommandCanBeWatched(t *testing.T) {
	r, ada, ben := twoPeople(t)
	id := r.must(running(nasty + "; sleep 4; echo after; sleep 3"))
	page := ada.shows(id, "evil")
	uiCheck := func(where, s string) {
		t.Helper()
		for _, bad := range []string{"\x1b", "\x07", "<script>alert", "\u202e"} {
			if strings.Contains(s, bad) {
				t.Errorf("%s has %q", where, bad)
			}
		}
		for _, want := range []string{"line 40", "‹U&#43;001B›", "&lt;script&gt;", "‹U&#43;202E›evil", "Running for", "It last printed something"} {
			if !strings.Contains(s, want) {
				t.Errorf("%s lacks %q", where, want)
			}
		}
	}
	uiCheck("the page", page)
	part := ada.get("/tasks/" + id + "/live")
	uiCheck("the part of the page", part)
	if strings.Contains(part, "<html") || !strings.Contains(part, `data-tail="/tasks/`+id+`/live"`) {
		t.Fatal(part)
	}

	// A key of hers sees the exact text; programs make it safe themselves.
	key := ada.newKey("watcher")
	var l daemon.APILive
	key.must(200, "GET", "/api/v1/tasks/"+id+"/live", nil, &l)
	if l.State != daemon.LiveRunning || !strings.Contains(l.Text, "line 40\n\x1b[2J") || l.Started == "" || l.Last == "" || l.Kept != l.Printed || l.CallID == "" {
		t.Fatalf("%+v", l)
	}

	// Somebody who may not see the task does not see its output either.
	bens := ben.newKey("his")
	for _, path := range []string{"/tasks/" + id + "/live", "/tasks/" + id} {
		if code, s := ben.send("GET", path); code != 404 || strings.Contains(s, "line 40") {
			t.Errorf("ben, %s: %d %s", path, code, words(s))
		}
	}
	if code, s := bens.send("GET", "/api/v1/tasks/"+id+"/live", nil); code != 404 || strings.Contains(s, "line") {
		t.Errorf("ben's key: %d %s", code, s)
	}
	// Signed out, nothing: it is checked on every request.
	ada.must("/logout")
	if code, s := ada.send("GET", "/tasks/"+id+"/live"); strings.Contains(s, "line 40") || !strings.Contains(s, loginForm) {
		t.Errorf("signed out: %d %s", code, words(s))
	}

	// The command line follows it to the end, and nothing it prints reaches the terminal as it is.
	out, err := r.cli("watch", id)
	if err != nil {
		t.Fatal(err, out)
	}
	for _, want := range []string{"line 40", "‹U+001B›[2J", "‹U+202E›evil", "after", "ended: done, exit code 0", id + "  done"} {
		if !strings.Contains(out, want) {
			t.Errorf("watch lacks %q:\n%s", want, out)
		}
	}
	if strings.ContainsAny(out, "\x1b\x07\u202e") || strings.Count(out, "line 7\n") != 1 {
		t.Errorf("watch:\n%q", out)
	}

	// Ended: the result in its place, and nothing live.
	ada = r.signInWith("ada")
	page = ada.get("/tasks/" + id)
	if strings.Contains(page, "data-tail") || !strings.Contains(page, "after") {
		t.Fatal(words(page))
	}
	key.must(200, "GET", "/api/v1/tasks/"+id+"/live", nil, &l)
	if l.State != daemon.LiveNone || l.Text != "" {
		t.Fatalf("%+v", l)
	}
	if s := ada.get("/tasks/" + id + "/live"); s != "" {
		t.Fatalf("ended, yet: %s", s)
	}
}

// Why a command failed is in its last lines, which it prints just before it ends.
func TestWatchShowsTheLastLines(t *testing.T) {
	r := newPhase2(t)
	for _, c := range []struct {
		lines, left int
	}{{5, 0}, {9000, 1}} {
		id := r.must(running(fmt.Sprintf("echo first; sleep 3; seq 1 %d; echo why it failed; exit 3", c.lines)))
		out, err := r.cli("watch", id)
		if err != nil {
			t.Fatal(err, out)
		}
		if !strings.Contains(out, fmt.Sprintf("\n%d\nwhy it failed\n", c.lines)) || strings.Count(out, "first\n") != 1 || !strings.Contains(out, "exit code 3") {
			t.Errorf("%d lines:\n%.600s", c.lines, out)
		}
		if strings.Count(out, "bytes left out") != c.left {
			t.Errorf("%d lines, left out said %d times", c.lines, strings.Count(out, "bytes left out"))
		}
	}
}

// Watching adds nothing to the log, and the result is what it would have been.
func TestTheLogIsTheSameWhetherSomebodyWatchedOrNot(t *testing.T) {
	r := newPhase2(t)
	ada := r.signIn()
	key := ada.newKey("k")
	log := func() string {
		var evs json.RawMessage
		if err := call(r.data, "GET", "/events", nil, &evs); err != nil {
			t.Fatal(err)
		}
		var task json.RawMessage
		var ts []core.Task
		call(r.data, "GET", "/tasks", nil, &ts)
		task, _ = json.Marshal(ts)
		files, _ := os.ReadDir(r.data + "/artifacts")
		return fmt.Sprint(string(evs), string(task), len(files))
	}
	cmd := "seq 1 20000; sleep 6; echo end"
	watched := r.must(running(cmd))
	ada.shows(watched, "20000")
	before := log()
	var wg sync.WaitGroup
	var looks atomic.Int32
	stop := time.Now().Add(3 * time.Second)
	for i := range 20 {
		wg.Go(func() {
			for time.Now().Before(stop) {
				switch i % 3 {
				case 0:
					ada.get("/tasks/" + watched + "/live")
				case 1:
					key.send("GET", "/api/v1/tasks/"+watched+"/live", nil)
				default:
					call(r.data, "GET", "/tasks/"+watched+"/live", nil, &daemon.APILive{})
				}
				looks.Add(1)
			}
		})
	}
	wg.Wait()
	if after := log(); after != before {
		t.Fatalf("%d looks changed the log", looks.Load())
	}
	alone := r.must(running(cmd))
	result := func(id string) string {
		x := r.settled(id)
		c := x.Steps[0].Call
		b, _ := json.Marshal(c.Result)
		return strings.ReplaceAll(strings.ReplaceAll(string(b), c.CallID, "ID"), x.ID, "TASK")
	}
	if a, b := result(watched), result(alone); a != b || !strings.Contains(a, "end") {
		t.Fatalf("watched: %s\nnot: %s", a, b)
	}
	t.Logf("%d looks in 3 s", looks.Load())
}

// After an emergency stop the page never says a command runs on as before.
func TestLiveOutputAfterAnEmergencyStop(t *testing.T) {
	r := newPhase2(t)
	ada := r.signIn()
	id := r.must(running("seq 1 50; sleep 60"))
	ada.shows(id, "50")
	ada.must("/halt", "reason", "test")
	r.until(20*time.Second, "the command stopped", func() bool {
		page := words(ada.get("/tasks/" + id))
		if strings.Contains(page, "Running for") && !strings.Contains(page, "It is being stopped") {
			t.Fatalf("stopped, yet: %s", page)
		}
		return strings.Contains(page, "It was stopped before it was done")
	})
	if s := ada.get("/tasks/" + id + "/live"); s != "" {
		t.Fatal(s)
	}
}

// After a kill of the daemon it shows the command again; after a kill of the hand
// it says it cannot, and then that nobody knows how the command ended.
func TestLiveOutputAfterAKillOfTheDaemonAndOfTheHand(t *testing.T) {
	r := newPhase2(t)
	ada := r.signIn()
	id := r.must(running("seq 1 50; sleep 60"))
	ada.shows(id, "50")
	kill9(r.daemon)
	r.startDaemon()
	r.waitUp()
	ada.base = r.webBase()
	ada.shows(id, "50")
	kill9(r.hand)
	r.until(3*time.Second, "word that the hand does not answer", func() bool {
		s := words(ada.get("/tasks/" + id))
		return strings.Contains(s, "does not answer just now") && !strings.Contains(s, "Running for")
	})
	r.until(20*time.Second, "the command marked unknown", func() bool {
		s := ada.get("/tasks/" + id)
		return strings.Contains(words(s), "may or may not have run") && !strings.Contains(s, "data-tail")
	})
}

var (
	measure    = flag.Bool("measure", false, "run the measurements")
	measureBin = flag.String("measure-bin", "", "measure this program, such as one built without the race detector")
)

// Measured, not checked: go test -run TestManyWatchers ./cmd/zmora -args -measure
func TestManyWatchersOfAFastCommand(t *testing.T) {
	if !*measure {
		t.Skip("give -measure to measure")
	}
	if *measureBin != "" {
		was := bin
		bin = *measureBin
		t.Cleanup(func() { bin = was })
	}
	r := newPhase2(t)
	ada := r.signIn()
	// As fast as it can, past what is kept; it writes how long that took.
	cmd := `s=$(date +%s%N); yes 'a line of output, as fast as it can' | head -c 400000000; e=$(date +%s%N); echo $(( (e-s)/1000000 )) > took`
	took := func(watchers int, pause time.Duration) (ms string, looks []time.Duration) {
		sp := running(cmd)
		sp.Output = "took"
		id := r.must(sp)
		r.until(20*time.Second, "it runs", func() bool { _, ok := core.Next(r.task(id)).(core.AwaitTool); return ok })
		var mu sync.Mutex
		var wg sync.WaitGroup
		done := make(chan struct{})
		for range watchers {
			wg.Go(func() {
				for {
					select {
					case <-done:
						return
					default:
					}
					began := time.Now()
					ada.get("/tasks/" + id + "/live")
					mu.Lock()
					looks = append(looks, time.Since(began))
					mu.Unlock()
					time.Sleep(pause)
				}
			})
		}
		r.settled(id)
		close(done)
		wg.Wait()
		b, _ := os.ReadFile(r.work + "/took")
		return strings.TrimSpace(string(b)), looks
	}
	stats := func(d []time.Duration) string {
		if len(d) == 0 {
			return "no looks"
		}
		sort.Slice(d, func(i, j int) bool { return d[i] < d[j] })
		return fmt.Sprintf("%d looks, median %s, 95%% %s, most %s", len(d), d[len(d)/2], d[len(d)*95/100], slices.Max(d))
	}
	for _, c := range []struct {
		n     int
		pause time.Duration
	}{{0, 0}, {20, time.Second}, {20, 0}, {0, 0}} {
		ms, looks := took(c.n, c.pause)
		t.Logf("%2d watchers, a look every %s each: 400 MB printed in %s ms; %s", c.n, c.pause, ms, stats(looks))
	}
}
