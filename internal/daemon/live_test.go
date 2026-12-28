package daemon

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"zmora/internal/core"
	"zmora/internal/hand"
)

func runningTask(callID, tool string) (core.Task, []core.Event) {
	in := json.RawMessage(`{"command":"make"}`)
	t := core.Task{ID: "t1", State: core.StateRunning, Spec: core.Spec{Goal: "g"},
		Steps: []core.Step{{N: 1, Call: &core.Call{ToolRequested: core.ToolRequested{CallID: callID, Tool: tool, Input: in}, State: core.CallStarted}}}}
	req, _ := json.Marshal(core.ToolRequested{Step: 1, CallID: callID, Tool: tool, Input: in})
	started, _ := json.Marshal(core.ToolStarted{CallID: callID, Hand: "h", Ledger: "l"})
	return t, []core.Event{{Seq: 1, Type: core.EvToolRequested, Payload: req}, {Seq: 2, Type: core.EvToolStarted, Payload: started}}
}

// The text in the part of the page with live output.
var tailText = regexp.MustCompile(`(?s)<pre class="code long tail-text"[^>]*>(.*?)</pre>`)

func TestUILiveOutputIsShownLikeFinishedOutput(t *testing.T) {
	evil := "ok\n\x1b[2J\x1b]0;owned\x07<script>alert(1)</script>‮abc​\x00\r�</pre><b>x"
	task, evs := runningTask("c1", "shell")
	now := time.Now().UTC()
	live := &LiveOutput{TaskID: "t1", CallID: "c1", State: LiveRunning, Tail: hand.Tail{Running: true, Text: evil, Before: 10, Size: 99,
		Started: now.Add(-90 * time.Second).Format(time.RFC3339Nano), Wrote: now.Add(-3 * time.Second).Format(time.RFC3339Nano)}}
	s := uiHTML(t, TaskPage{T: task, Events: evs, Live: live})
	m := tailText.FindStringSubmatch(s)
	if m == nil {
		t.Fatal("no live output on the page")
	}
	// Exactly what a finished output with the same text shows.
	fin := uiHTML(t, TaskPage{T: task, Events: append(evs, core.Event{Seq: 3, Type: core.EvToolFinished, Payload: mustMarshal(core.ToolFinished{CallID: "c1", State: "done", Output: evil})})})
	if !strings.Contains(fin, m[1]) {
		t.Fatalf("shown otherwise than a finished output: %s", m[1])
	}
	uiLacks(t, s, "\x1b", "\x07", "\x00", "\r", "<script>", "</pre><b>", "​")
	uiHas(t, s, "‹U&#43;001B›", "&lt;script&gt;", "‹U&#43;202E›", `data-tail="/tasks/t1/live"`, "Running for", "1m</time>", "It last printed something", "This is the end of it")
	if strings.Contains(regexp.MustCompile(`(value|action|href|data-key|id|data-decision)="[^"]*"`).ReplaceAllString(s, ""), "‮") {
		t.Error("a bare right-to-left override")
	}
	// It is under the step that runs.
	if i, j := strings.Index(s, "Running a command"), strings.Index(s, `class="tail"`); i < 0 || j < i {
		t.Errorf("not under the running step: %d %d", i, j)
	}
	// Ended: the normal result, no live part.
	uiLacks(t, fin, `data-tail`)

	for state, want := range map[string]string{LiveAway: "does not answer just now", LiveBusy: "Many people are looking"} {
		s := uiHTML(t, TaskPage{T: task, Events: evs, Live: &LiveOutput{TaskID: "t1", CallID: "c1", State: state}})
		uiHas(t, s, want)
		uiLacks(t, s, "tail-text")
	}
	// It printed more than is kept: it says so, rather than look stuck.
	live.Size, live.Printed = 64<<20, 300<<20
	uiHas(t, uiHTML(t, TaskPage{T: task, Events: evs, Live: live}), "It printed 300.0 MB. Only the first 64.0 MB are kept")
	// The hand has nothing yet: a place for it, which the script fills in.
	s = uiHTML(t, TaskPage{T: task, Events: evs})
	uiHas(t, s, `<div class="tail" id="tail-c1" data-tail="/tasks/t1/live"></div>`)
}

func mustMarshal(v any) json.RawMessage { b, _ := json.Marshal(v); return b }

func TestOnlyACommandOfTheHandThatRunsHasLiveOutput(t *testing.T) {
	task, _ := runningTask("c1", "shell")
	if c, ok := runningCall(task); !ok || c.CallID != "c1" {
		t.Fatal("the running command is not found")
	}
	task.Steps[0].Call.State = core.CallFinished
	if _, ok := runningCall(task); ok {
		t.Fatal("an ended command")
	}
	inside, _ := runningTask("c2", "note_search")
	if !core.IsInside("note_search") {
		t.Skip("note_search is not run by the harness any more")
	}
	if _, ok := runningCall(inside); ok {
		t.Fatal("a tool the harness runs itself")
	}
}

func TestEverybodyWhoLooksWithinASecondSharesOneRead(t *testing.T) {
	var c liveReads
	var n atomic.Int32
	read := func(context.Context) (hand.Tail, error) {
		n.Add(1)
		time.Sleep(50 * time.Millisecond)
		return hand.Tail{Running: true, Text: "x"}, nil
	}
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if tl, err := c.get(context.Background(), "a", read); err != nil || tl.Text != "x" {
				t.Error(err, tl)
			}
		})
	}
	wg.Wait()
	if n.Load() != 1 {
		t.Fatalf("%d reads for 20 people", n.Load())
	}
	time.Sleep(liveFresh)
	c.get(context.Background(), "a", read)
	if n.Load() != 2 {
		t.Fatalf("an old answer was given again: %d reads", n.Load())
	}
}

func TestReadsAtOnceAreLimited(t *testing.T) {
	var c liveReads
	hold := make(chan struct{})
	var at atomic.Int32
	slow := func(context.Context) (hand.Tail, error) { at.Add(1); <-hold; return hand.Tail{Running: true}, nil }
	var wg sync.WaitGroup
	for i := range liveReaders {
		wg.Go(func() { c.get(context.Background(), string(rune('a'+i)), slow) })
	}
	for at.Load() < liveReaders {
		time.Sleep(time.Millisecond)
	}
	began := time.Now()
	_, err := c.get(context.Background(), "z", slow)
	if err != errLiveBusy || time.Since(began) > 100*time.Millisecond || at.Load() != liveReaders {
		t.Fatalf("%v after %s, %d reads", err, time.Since(began), at.Load())
	}
	close(hold)
	wg.Wait()
	if _, err := c.get(context.Background(), "z", func(context.Context) (hand.Tail, error) { return hand.Tail{}, nil }); err != nil {
		t.Fatal("still full: ", err)
	}
}
