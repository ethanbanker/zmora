package daemon

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"zmora/internal/core"
)

func logOf(evs ...any) (out []core.Event) {
	for i := 0; i < len(evs); i += 2 {
		b, _ := json.Marshal(evs[i+1])
		out = append(out, core.Event{Seq: int64(i/2 + 1), TS: "2026-01-02T03:04:05Z", TaskID: "t1", Type: evs[i].(string), Payload: b})
	}
	return out
}

func ran(cmd string, verify bool, fin core.ToolFinished) []core.Event {
	in := mustMarshal(map[string]string{"command": cmd})
	return logOf(core.EvToolRequested, core.ToolRequested{CallID: "c", Tool: "shell", Input: in, Verify: verify},
		core.EvToolStarted, core.ToolStarted{CallID: "c", Hand: "h"}, core.EvToolFinished, fin)
}

// What a page shows before anything is unfolded.
func folded(page string) string {
	cut := regexp.MustCompile(`(?s)<details class="fold adv".*?</details></details>`)
	return cut.ReplaceAllString(page, "")
}

func TestTheTimelineIsForPeople(t *testing.T) {
	evs := logOf(
		core.EvTaskCreated, core.Spec{Goal: "what can you do", Brief: "what can you do", Tier: core.TierAuto},
		core.EvTaskDispatched, core.Dispatched{Tier: core.TierOrchestrator, Reason: "it may send something out", Ask: []string{core.AskMadeUp}, Small: &core.HandOver{Steps: 20, Tokens: 4096}},
		core.EvAsideRequested, core.AsideRequested{Key: core.AsideTitle},
		core.EvAsideAnswered, core.AsideAnswered{Key: core.AsideTitle, Role: "title", Model: "tiny-1", Used: "Explain what you can do"},
		core.EvModelRequested, core.ModelRequested{Step: 1, Tier: core.TierOrchestrator, Model: "mid"},
		core.EvModelResponded, core.ModelResponded{Step: 1, Model: "mid-1", Action: core.Action{Kind: core.ActComplete, Summary: "I can.", Evidence: json.RawMessage(`{"from":"general knowledge"}`)}},
		core.EvGateChecked, core.GateChecked{Step: 1},
		core.EvToolRequested, core.ToolRequested{CallID: "c", Tool: "shell", Input: mustMarshal(map[string]string{"command": core.LastCheck(core.Spec{OwnCopy: true})}), Verify: true},
		core.EvToolStarted, core.ToolStarted{CallID: "c", Hand: "h"},
		core.EvToolFinished, core.ToolFinished{CallID: "c", State: "done", Output: "\nNo files were changed.\n"},
		core.EvTaskCompleted, core.Completed{Summary: "I can.", Evidence: json.RawMessage(`{"from":"general knowledge","page":"https://example.org/a","bad":"javascript:alert(1)"}`), Artifacts: []string{"a.md"}},
		"some.new_event", map[string]int{"tokens": 7})
	task := core.Task{ID: "t1", State: core.StateDone, Spec: core.Spec{Goal: "what can you do"}, Result: &core.Completed{Summary: "I can.", Evidence: json.RawMessage(`{"from":"general knowledge","page":"https://example.org/a","bad":"javascript:alert(1)"}`), Artifacts: []string{"a.md"}}}
	page := uiHTML(t, TaskPage{T: task, Events: evs})
	uiHas(t, page, "task.dispatched", "made-up-address", "some.new_event") // all of it is still there
	seen := folded(page)
	seen = seen[strings.Index(seen, "What happened"):strings.Index(seen, "<aside")]
	uiHas(t, seen, "Took on the request", "“what can you do”", "Went to the orchestrator model, because it may send things out of this machine", "Named it “Explain what you can do”",
		"Wrote the answer", "Based on general knowledge.", "No files were changed", "No test was given with this request, so none was run.", "Finished", `href="/tasks/t1/files/0"`)
	uiHas(t, seen, "orchestrator: mid") // the route is shown, not folded away
	uiLacks(t, seen, "dispatched", "made-up", "aside", "Aside", "4096", "token", "true #", "Tested", "passed", "{", "some.new", "Some new")
	uiHas(t, page, `<a href="https://example.org/a" rel="noopener noreferrer" target="_blank">`)
	uiLacks(t, page, `href="javascript:`)
}

func TestWhatACommandDid(t *testing.T) {
	ok := func(out string) core.ToolFinished {
		return core.ToolFinished{CallID: "c", State: "done", Output: out, OutputSize: int64(len(out))}
	}
	for _, x := range []struct {
		cmd    string
		verify bool
		fin    core.ToolFinished
		title  string
		text   string
	}{
		{"cat notes/plan.md", false, ok("a\nb\n"), "Read notes/plan.md", "2 lines came back."},
		{"cd app && grep -rn 'opening hours' . 2>/dev/null | head -20", false, ok(""), "Searched the files for “opening hours”", "Done. There was nothing to report."},
		{"rm old.txt", false, core.ToolFinished{State: "done", ExitCode: 1, Output: "rm: no such file"}, "Tried to delete old.txt", "It did not work. It said: rm: no such file"},
		{"date", false, ok("Mon\n"), "Looked at the clock", "The answer: Mon"},
		{"go test ./...", true, ok("ok\n"), "Tested the result, and it passed", ""},
		{"go test ./...", true, core.ToolFinished{State: "done", ExitCode: 1, Output: "FAIL x"}, "Tested the result, and it did not pass", "It said: FAIL x"},
		// Not one simple command, so it is not put in words that could be wrong.
		{"cat a; rm -rf b", false, ok(""), "Ran a command", "Done. There was nothing to report."},
		{"cat $(rm b)", false, ok(""), "Ran a command", "Done. There was nothing to report."},
		{"cat a > b", false, ok(""), "Ran a command", "Done. There was nothing to report."},
		{"cat a | sh", false, ok(""), "Ran a command", "Done. There was nothing to report."},
		{"cat a\nrm b", false, ok(""), "Ran a command", "Done. There was nothing to report."},
		{"cat 'a", false, ok(""), "Ran a command", "Done. There was nothing to report."},
		{"find . -delete", false, ok(""), "Ran a command", "Done. There was nothing to report."},
		{"sed -i s/a/b/ x", false, ok(""), "Ran a command", "Done. There was nothing to report."},
	} {
		l := uiTimeline(ran(x.cmd, x.verify, x.fin))
		if len(l) != 1 || l[0].Title != x.title || l[0].Text != x.text {
			t.Errorf("%s: %q, %q", x.cmd, l[0].Title, l[0].Text)
		}
	}
	// Which files a check brought into the work folder is only believed from the hand.
	l := uiTimeline(ran("true # no check was given, only keep the files", true, ok("\nNow in the workspace: a.md, b.md\n")))
	if l[0].Title != "Kept the files it worked on" || len(l[0].List) != 2 {
		t.Errorf("%+v", l[0])
	}
	if l := uiTimeline(ran("cat a", false, ok("Now in the workspace: x\n"))); len(l[0].List) != 0 {
		t.Error("a command's own output was taken for the hand's")
	}
}

func TestACallThatWaitsOrWasRefusedDidNotRun(t *testing.T) {
	in := mustMarshal(map[string]string{"command": "rm a.txt"})
	evs := logOf(core.EvToolRequested, core.ToolRequested{CallID: "c", Tool: "shell", Input: in}, core.EvApprovalRequested, map[string]string{})
	if l := uiTimeline(evs); l[0].Title != "Wants to delete a.txt" {
		t.Errorf("%q", l[0].Title)
	}
	evs = append(evs, logOf(core.EvApprovalDecided, core.Decided{Decision: core.Deny, By: "ada", Reason: "keep it"})...)
	if l := uiTimeline(evs); l[0].Title != "Did not delete a.txt" || !strings.HasPrefix(l[0].Why, "Ada said no after ") {
		t.Errorf("%q, %q", l[0].Title, l[0].Why)
	}
}
