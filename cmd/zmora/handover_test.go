package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"zmora/internal/core"
	"zmora/internal/fake"
	"zmora/internal/model"
)

// A local model that never gets done hands over to the worker model. Where there is
// no worker model it may go on.
func TestALocalModelThatDoesNotFinishHandsOver(t *testing.T) {
	r := newFresh(t)
	p := r.signIn()
	var calls atomic.Int32
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if !strings.HasSuffix(q.URL.Path, "/chat/completions") {
			io.WriteString(w, `{"data":[{"id":"small-model"}]}`)
			return
		}
		name, args := "shell", fmt.Sprintf(`{\"command\":\"echo %d\"}`, calls.Add(1))
		if calls.Load() > 8 {
			name, args = "complete", `{\"summary\":\"done\",\"evidence\":{\"looked\":\"yes\"}}`
		}
		fmt.Fprintf(w, `data: {"model":"small-model","choices":[{"finish_reason":"tool_calls","delta":{"tool_calls":[{"index":0,"function":{"name":%q,"arguments":"%s"}}]}}],"usage":{"prompt_tokens":1000,"completion_tokens":100}}`+"\n\n", name, args)
	}))
	defer slow.Close()
	p.provider("Home", slow.URL, false)
	p.provider("Big", newServer(t).URL, false)
	p.chain(core.TierHelpers, model.Tell, "home")

	run := func() core.Task {
		calls.Store(0)
		return r.settled(r.must(core.Spec{Goal: "count", Brief: "count to three", Tier: core.TierHelpers, Scope: []string{"."}, Output: core.ReadOnly, Verification: "by eye"}))
	}
	if code, page := p.post("/rules", url.Values{"depth": {"2"}, "children": {"8"}, "tokens": {"9000"}, "minutes": {"7"}, "usd": {"0.25"}, "helper_wait": {"3"}, "board_wait": {"48"}, "small_steps": {"4"}, "small_tokens": {"5000"}, "skills_dir": {""}}); code != 200 || !strings.Contains(page, `name="small_steps" type="number" min="3" max="100" value="4"`) {
		t.Fatalf("%d %s", code, words(page))
	}
	if x := run(); x.State != core.StateDone || x.Tier != core.TierHelpers || len(x.Steps) != 9 {
		t.Fatalf("alone: %s %s at %s after %d steps", x.State, x.Detail, x.Tier, len(x.Steps))
	}
	p.chain(core.TierOrchestrator, model.Tell, "big")
	x := run()
	if x.State != core.StateDone || x.Tier != core.TierOrchestrator || len(x.Steps) != 5 || !strings.Contains(strings.Join(x.Prior, ""), core.ReasonOutgrown) {
		t.Fatalf("%s %s at %s after %d steps, %q", x.State, x.Detail, x.Tier, len(x.Steps), x.Prior)
	}
	r.refused("Tokens of a small model: a whole number from 500", "rules", "set", "--small-tokens", "250", "--as", "ada")
	r.cliOK("rules", "set", "--small-tokens", "700", "--as", "ada")
	if out := r.cliOK("rules", "show", "--as", "ada"); !strings.Contains(out, " 700\n") || !strings.Contains(out, "hands over") {
		t.Error(out)
	}
	r.checkReplay()
}

// A small model that would delete what nobody named hands over, and nothing is gone.
func TestASmallModelDoesNotGuessWhatToDelete(t *testing.T) {
	r := newPhase2(t)
	for brief, want := range map[string]string{
		"Remove the files in d nobody uses any more.": core.TierOrchestrator,
		"Delete old.txt in d.":                        core.TierHelpers,
	} {
		os.MkdirAll(r.work+"/d", 0o755)
		os.WriteFile(r.work+"/d/old.txt", []byte("accounts\n"), 0o644)
		time.Sleep(10 * time.Millisecond)
		script := fake.Script{Tiers: map[string][]fake.Turn{
			core.TierHelpers:      {{Action: shell("cd d && ls | xargs rm")}, finish()},
			core.TierOrchestrator: {finish()},
		}}
		b, _ := json.Marshal(script)
		x := r.settled(r.must(core.Spec{Goal: brief, Brief: string(b), Tier: core.TierHelpers, Scope: []string{"."}, Output: "d", Verification: "$ test -d d"}))
		_, err := os.Stat(r.work + "/d/old.txt")
		if x.State != core.StateDone || x.Tier != want || (err == nil) != (want == core.TierOrchestrator) {
			t.Errorf("%s: %s %s at %s, file: %v", brief, x.State, x.Detail, x.Tier, err)
		}
		if want == core.TierOrchestrator && !strings.Contains(strings.Join(x.Prior, ""), "d/old.txt, which nobody named") {
			t.Errorf("why is not said: %q", x.Prior)
		}
	}
	r.checkReplay()
}

// Whoever has only a worker model can have everything done. What was to have a better
// model than the one that failed does not go back to that one.
func TestOneModelIsEnough(t *testing.T) {
	r := newFresh(t)
	p := r.signIn()
	p.provider("Big", newServer(t).URL, false)
	p.chain(core.TierOrchestrator, model.Tell, "big")
	sp := core.Spec{Goal: "count", Brief: "count to three", Tier: core.TierAuto, Scope: []string{"."}, Output: core.ReadOnly, Verification: "$ true"}
	for tier, change := range map[string]func(*core.Spec){
		core.TierHelpers: func(*core.Spec) {},
		core.TierDeep:    func(s *core.Spec) { s.Uncertain = true },
	} {
		x := sp
		change(&x)
		id := r.must(x)
		done := r.settled(id)
		why := ""
		for _, e := range r.events(core.EvTaskDispatched) {
			if e.TaskID == id {
				why = string(e.Payload)
			}
		}
		if done.State != core.StateDone || done.Tier != core.TierOrchestrator || !strings.Contains(why, "no model is set up for "+tier) {
			t.Errorf("%s: %s at %s, %s %s", tier, done.State, done.Tier, done.Detail, why)
		}
	}
	sp.Goal, sp.Verification = "count again", "$ false"
	// Work that keeps failing its check waits for its person, for that reason: with no
	// deep model it is not moved up to one, to stop at "No model was available".
	if x := r.settled(r.must(sp)); x.State != core.StateBlocked || x.Tier != core.TierOrchestrator || x.Reason != core.ReasonFailures || strings.Contains(x.Detail, "nothing is set up") {
		t.Errorf("%s at %s: %s: %s, %q", x.State, x.Tier, x.Reason, x.Detail, x.Prior)
	} else if core.CanRaise(x) {
		t.Error("it offers a stronger model, and there is none")
	}
	r.checkReplay()
}

// A model above the local tier sees four times as much of a long output, and the log
// does not grow for it. A local one keeps the ends and where the rest is.
func TestALargerModelSeesMoreOfALongOutput(t *testing.T) {
	r := newFresh(t)
	p := r.signIn()
	var last atomic.Value
	m := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if !strings.HasSuffix(q.URL.Path, "/chat/completions") {
			io.WriteString(w, `{"data":[{"id":"some-model"}]}`)
			return
		}
		body, _ := io.ReadAll(q.Body)
		name, args := "complete", `{\"summary\":\"done\",\"evidence\":{\"looked\":\"yes\"}}`
		if _, goal, ok := strings.Cut(string(body), "GOAL: print "); !ok {
			// something else is asked, such as the check of a new provider
		} else if !strings.Contains(string(body), `"role":"tool"`) {
			size := strings.Fields(goal)[0]
			name, args = "shell", `{\"command\":\"seq -w 1 `+size+`\"}`
		} else {
			last.Store(string(body))
		}
		fmt.Fprintf(w, `data: {"model":"some-model","choices":[{"finish_reason":"tool_calls","delta":{"tool_calls":[{"index":0,"function":{"name":%q,"arguments":"%s"}}]}}],"usage":{"prompt_tokens":1000,"completion_tokens":100}}`+"\n\n", name, args)
	}))
	defer m.Close()
	p.provider("Home", m.URL, false)
	p.chain(core.TierHelpers, model.Tell, "home")
	p.chain(core.TierOrchestrator, model.Tell, "home")
	for _, c := range []struct {
		tier               string
		lines, middle, end string
		sees, told         bool
	}{
		{core.TierOrchestrator, "2000", "\\n1000\\n", "\\n2000", true, false}, // 10,000 bytes
		{core.TierHelpers, "2000", "\\n1000\\n", "\\n2000", false, true},
		{core.TierOrchestrator, "9000", "\\n4500\\n", "\\n9000", false, true}, // 45,000 bytes
		{core.TierOrchestrator, "9000", "\\n1500\\n", "\\n9000", true, true},  // 7,500 bytes from the start
	} {
		x := r.settled(r.must(core.Spec{Goal: "print " + c.lines + " lines", Brief: "print them", Tier: c.tier, Scope: []string{"."}, Output: core.ReadOnly, Verification: "by eye"}))
		if x.State != core.StateDone || x.Tier != c.tier {
			t.Fatalf("%s at %s: %s", x.State, x.Tier, x.Detail)
		}
		got := last.Load().(string)
		if sees, told := strings.Contains(got, c.middle), strings.Contains(got, "All of it is in the file /tmp/"); sees != c.sees || told != c.told || !strings.Contains(got, c.end) {
			t.Errorf("%s, %s lines: sees %q %v, is told where the rest is %v, sees the end %v", c.tier, c.lines, c.middle, sees, told, strings.Contains(got, c.end))
		}
		if n := len(x.Steps[0].Call.Result.Output); n > core.InlineOutput+500 {
			t.Errorf("%d bytes went into the log", n)
		}
	}
	r.checkReplay()
}

// A task left to the program that would start on local is sorted first. Long work goes
// to the worker at once, with what memory has about it, and short work stays.
func TestLongWorkDoesNotStartOnLocal(t *testing.T) {
	r := withRoles(t)
	r.remembersPort()
	run := func(tier, goal string) core.Task {
		sp := brief(fake.Script{Turns: []fake.Turn{finish()}})
		sp.Goal, sp.Tier, sp.Output, sp.Verification = goal, tier, core.ReadOnly, "$ true"
		return r.settled(r.must(sp))
	}
	asked := func(x core.Task) bool { return x.Asides[core.AsideSize].Done }
	x := run(core.TierAuto, "long work on the staging database port")
	if x.State != core.StateDone || x.Tier != core.TierOrchestrator || len(x.Steps) != 1 || !asked(x) || !strings.Contains(strings.Join(x.Prior, ""), "long work") {
		t.Errorf("long: %s at %s after %d steps, asked %v, %q", x.State, x.Tier, len(x.Steps), asked(x), x.Prior)
	}
	if !strings.Contains(core.Reminder(x), "5433") {
		t.Errorf("the worker was not told what memory has: %q", core.Reminder(x))
	}
	x = run(core.TierAuto, "a look at the staging database port")
	if x.State != core.StateDone || x.Tier != core.TierHelpers || !asked(x) || core.Reminder(x) != "" {
		t.Errorf("short: %s at %s, asked %v, shown %q", x.State, x.Tier, asked(x), core.Reminder(x))
	}
	// Whoever chose local meant it.
	if x = run(core.TierHelpers, "long work on something else"); x.State != core.StateDone || x.Tier != core.TierHelpers || asked(x) {
		t.Errorf("chosen: %s at %s, asked %v", x.State, x.Tier, asked(x))
	}
	r.checkReplay()
}
