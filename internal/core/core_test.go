package core

import (
	"encoding/json"
	"fmt"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// The core must not be able to do I/O. Anything not listed fails the build.
func TestCoreImportsNoIO(t *testing.T) {
	allowed := map[string]bool{"crypto/sha256": true, "encoding/hex": true, "encoding/json": true,
		"errors": true, "fmt": true, "path": true, "regexp": true, "sort": true, "strings": true, "unicode": true}
	files, _ := filepath.Glob("*.go")
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		ast, err := parser.ParseFile(token.NewFileSet(), f, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, im := range ast.Imports {
			if p, _ := strconv.Unquote(im.Path.Value); !allowed[p] {
				t.Errorf("%s imports %s", f, p)
			}
		}
	}
}

func ev(typ string, p any) Event {
	b, _ := json.Marshal(p)
	return Event{TaskID: "t_1", Profile: "ada", Type: typ, Payload: b}
}

func must(t *testing.T, task Task, evs ...Event) Task {
	t.Helper()
	for _, e := range evs {
		var err error
		if task, err = Apply(task, e); err != nil {
			t.Fatal(err)
		}
	}
	return task
}

func started(t *testing.T) Task {
	return must(t, Task{}, ev(EvTaskCreated, Spec{Goal: "g", Brief: "b", Capabilities: []string{"work"}}), ev(EvTaskDispatched, struct{}{}))
}

// answer plays one model reply and every pure decision that follows from it.
func answer(t *testing.T, task Task, a Action) Task {
	t.Helper()
	req := Next(task).(CallModel).Request
	task = must(t, task, ev(EvModelRequested, req), ev(EvModelResponded, ModelResponded{Step: req.Step, Attempt: req.Attempt, Action: a}))
	return settlePure(t, task)
}

func settlePure(t *testing.T, task Task) Task {
	for {
		e, ok := Next(task).(Emit)
		if !ok {
			return task
		}
		task = must(t, task, ev(e.Type, e.Payload))
	}
}

func raw(s string) json.RawMessage { return json.RawMessage(s) }

func TestGateFailsClosed(t *testing.T) {
	for name, a := range map[string]Action{
		"no summary":      {Kind: ActComplete, Evidence: raw(`{"tests":"12 passed"}`)},
		"no evidence":     {Kind: ActComplete, Summary: "done"},
		"empty object":    {Kind: ActComplete, Summary: "done", Evidence: raw(`{}`)},
		"hollow evidence": {Kind: ActComplete, Summary: "done", Evidence: raw(`{"tests":"","n":[null]}`)},
		"unparseable":     {Kind: ActInvalid, Reason: "not JSON"},
	} {
		t.Run(name, func(t *testing.T) {
			task := started(t)
			for i := 0; i < MaxRefusals; i++ {
				if task.State != StateRunning {
					t.Fatalf("stopped after %d refusals", i)
				}
				task = answer(t, task, a)
			}
			if task.State != StateBlocked || task.Reason != "refusal_limit" || len(task.Steps) != MaxRefusals {
				t.Fatalf("got %s/%s after %d steps", task.State, task.Reason, len(task.Steps))
			}
		})
	}
}

func TestGateArtifacts(t *testing.T) {
	a := Action{Kind: ActComplete, Summary: "done", Evidence: raw(`"12 passed"`), Artifacts: []string{"x"}}
	task := answer(t, started(t), a)
	if _, ok := Next(task).(CheckArtifacts); !ok {
		t.Fatalf("want an artifact check, got %T", Next(task))
	}
	if _, err := Apply(task, ev(EvTaskCompleted, Completed{Summary: "done", Evidence: raw(`"x"`)})); err == nil {
		t.Fatal("completion entered the log without passing the gate")
	}
	bad := settlePure(t, must(t, task, ev(EvGateChecked, GateChecked{Step: 1, Missing: []string{"x"}})))
	if bad.State != StateRunning || bad.Refusals != 1 {
		t.Fatalf("missing artifact: got %s, %d refusals", bad.State, bad.Refusals)
	}
	good := settlePure(t, must(t, task, ev(EvGateChecked, GateChecked{Step: 1})))
	if good.State != StateDone {
		t.Fatalf("got %s", good.State)
	}
}

func TestModelErrorsAreBounded(t *testing.T) {
	task := started(t)
	for i := 1; i <= MaxModelErrors; i++ {
		req := Next(task).(CallModel).Request
		if req.Duplicate {
			t.Fatal("a failed call is not a duplicate")
		}
		task = must(t, task, ev(EvModelRequested, req), ev(EvModelFailed, ModelFailed{Step: 1, Attempt: i, Error: "x"}))
	}
	if task = settlePure(t, task); task.Reason != "model_unavailable" {
		t.Fatalf("got %s/%s", task.State, task.Reason)
	}
}

func TestInterruptedModelCallIsMarkedDuplicate(t *testing.T) {
	task := started(t)
	task = must(t, task, ev(EvModelRequested, Next(task).(CallModel).Request))
	if r := Next(task).(CallModel).Request; !r.Duplicate || r.Attempt != 2 || r.Step != 1 {
		t.Fatalf("got %+v", r)
	}
}

func TestCrashLoopStopsPayingForModelCalls(t *testing.T) {
	task := started(t)
	for i := 0; i < MaxCutOff; i++ {
		task = must(t, task, ev(EvModelRequested, Next(task).(CallModel).Request))
	}
	if task = settlePure(t, task); task.Reason != "model_cut_off" {
		t.Fatalf("got %s/%s", task.State, task.Reason)
	}
}

func TestLostCallNeedsAHuman(t *testing.T) {
	task := answer(t, started(t), Action{Kind: ActTool, Tool: "shell", Input: raw(`{"command":"x"}`)})
	c := Next(task).(StartTool).Call
	task = must(t, task, ev(EvToolStarted, ToolStarted{CallID: c.CallID, Ledger: "L"}))
	if got := Next(task).(AwaitTool).Call.CallID; got != c.CallID {
		t.Fatal("call id changed")
	}
	lost := must(t, task, ev(EvToolLost, ToolLost{CallID: c.CallID, Reason: "hand restarted"}))
	if _, ok := Next(lost).(Wait); !ok || lost.Reason != ReasonMayHaveRun {
		t.Fatalf("a lost call must wait, got %T", Next(lost))
	}
	rerun := must(t, lost, ev(EvTaskResolved, Resolved{Decision: ResolveRerun, By: "ada"}))
	if n := Next(rerun).(StartTool).Call; n.CallID == c.CallID || n.Attempt != 2 {
		t.Fatalf("a rerun needs its own id: %+v", n)
	}
	ran := must(t, lost, ev(EvTaskResolved, Resolved{Decision: ResolveRan, By: "ada"}))
	if _, ok := Next(ran).(CallModel); !ok {
		t.Fatalf("got %T", Next(ran))
	}
	// Earlier snapshots are untouched by later events.
	if lost.Steps[0].Call.State != CallLost || task.Steps[0].Call.State != CallStarted {
		t.Fatal("Apply mutated its input")
	}
}

func TestIllegalEventsAreRejected(t *testing.T) {
	task := answer(t, started(t), Action{Kind: ActTool, Tool: "shell", Input: raw(`{"command":"x"}`)})
	id := Next(task).(StartTool).Call.CallID
	for name, e := range map[string]Event{
		"finish before start": ev(EvToolFinished, ToolFinished{CallID: id}),
		"second dispatch":     ev(EvTaskDispatched, struct{}{}),
		"stray response":      ev(EvModelResponded, ModelResponded{Step: 1, Attempt: 1}),
		"unknown type":        ev("nope", struct{}{}),
	} {
		if _, err := Apply(task, e); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func brief() Spec {
	return Normalize(Spec{Goal: "count lines", Brief: "count lines in a.txt", Scope: []string{"."}, Output: "out/n", Verification: "$ test -s out/n"})
}

func begin(t *testing.T, sp Spec) Task {
	t.Helper()
	if bad := Validate(sp, true); len(bad) > 0 {
		t.Fatal(bad)
	}
	tier, why := Route(sp)
	return must(t, Task{}, ev(EvTaskCreated, sp), ev(EvTaskDispatched, Dispatched{Tier: tier, Reason: why}))
}

func TestBriefValidation(t *testing.T) {
	for want, change := range map[string]func(*Spec){
		"goal":         func(s *Spec) { s.Goal = "" },
		"brief":        func(s *Spec) { s.Brief = " " },
		"verification": func(s *Spec) { s.Verification = "$ " },
		"scope":        func(s *Spec) { s.Scope = nil },
		"output":       func(s *Spec) { s.Scope = []string{"src"} },
		"tier":         func(s *Spec) { s.Tier = "opus" },
		"lifetime":     func(s *Spec) { s.Lifetime = "forever" },
		"capabilities": func(s *Spec) { s.Capabilities = []string{"work", "destructive"} },
		"budget":       func(s *Spec) { s.Budget.MaxTokens = -1 },
		"parent_id":    func(s *Spec) { s.ParentID = "t_1" },
	} {
		sp := brief()
		change(&sp)
		if bad := Validate(sp, true); len(bad) != 1 || !strings.HasPrefix(bad[0], want+": ") {
			t.Errorf("%s: got %q", want, bad)
		}
	}
	sp := brief()
	sp.Output = "../x"
	if Validate(sp, true) == nil {
		t.Error("output may leave the workspace")
	}
	if _, bad := ParseBrief(raw(`{"goal":"g","budget":{"max_dollars":1},"verfication":"x"}`)); len(bad) != 2 {
		t.Errorf("typos accepted: %q", bad)
	}
	sp = brief()
	sp.Tier = TierOrchestrator
	if bad := Validate(sp, false); bad != nil {
		t.Errorf("a brief may name the orchestrator tier: %v", bad)
	}
	// Lead mode is the harness's to set, never a brief's.
	if _, bad := ParseBrief(raw(`{"goal":"g","brief":"b","tier":"orchestrator","lead":true}`)); len(bad) == 0 {
		t.Error("a brief may not ask for lead mode")
	}
	// Old tier names fold to the new ones at the door.
	for old, want := range map[string]string{"worker": TierOrchestrator, "local": TierHelpers, "light": TierSmall} {
		got, _ := ParseBrief(raw(`{"goal":"g","brief":"b","tier":"` + old + `"}`))
		if got.Tier != want {
			t.Errorf("brief tier %q became %q, want %q", old, got.Tier, want)
		}
	}
}

func TestRoute(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*Spec)
		want   string
	}{
		"verifiable":        {func(s *Spec) {}, TierHelpers},
		"extraction":        {func(s *Spec) { s.Verification = "40 rows"; s.Playbook = "extraction" }, TierHelpers},
		"prose":             {func(s *Spec) { s.Goal = "write a launch post" }, TierOrchestrator},
		"review":            {func(s *Spec) { s.Playbook = "review" }, TierOrchestrator},
		"no command":        {func(s *Spec) { s.Verification = "reads well" }, TierOrchestrator},
		"ambiguous":         {func(s *Spec) { s.Goal = "clean up the old files and tell stakeholders" }, TierOrchestrator},
		"ambiguous, forced": {func(s *Spec) { s.Goal = "clean up the old files"; s.Tier = TierHelpers }, TierOrchestrator},
		"sends, forced":     {func(s *Spec) { s.Capabilities = append(s.Capabilities, ClassExternalWrite); s.Tier = TierHelpers }, TierOrchestrator},
		"sends":             {func(s *Spec) { s.Capabilities = append(s.Capabilities, ClassExternalWrite) }, TierOrchestrator},
		"unchecked, forced": {func(s *Spec) {
			s.Verification = "looks right"
			s.Playbook = "none"
			s.Output = "out"
			s.Tier = TierHelpers
		}, TierOrchestrator},
		"only reads": {func(s *Spec) {
			s.Verification = "looks right"
			s.Playbook = "none"
			s.Output = ReadOnly
			s.Tier = TierHelpers
		}, TierHelpers},
		"sorting":          {func(s *Spec) { s.Playbook = "classification" }, TierSmall},
		"sorting, unclear": {func(s *Spec) { s.Playbook = "triage"; s.Goal = "sort whatever is there" }, TierOrchestrator},
		"sorting, sends":   {func(s *Spec) { s.Playbook = "triage"; s.Capabilities = append(s.Capabilities, ClassExternalWrite) }, TierOrchestrator},
		"light, sends":     {func(s *Spec) { s.Tier = TierSmall; s.Capabilities = append(s.Capabilities, ClassExternalWrite) }, TierOrchestrator},
		"light":            {func(s *Spec) { s.Tier = TierSmall; s.Verification = "by eye" }, TierSmall},
		"tagged":           {func(s *Spec) { s.Goal = "DEEP-REASONING: count lines" }, TierDeep},
		"uncertain":        {func(s *Spec) { s.Uncertain = true }, TierDeep},
		"explicit":         {func(s *Spec) { s.Tier = TierOrchestrator }, TierOrchestrator},
	} {
		sp := brief()
		c.change(&sp)
		if got, why := Route(sp); got != c.want || why == "" {
			t.Errorf("%s: %s (%s), want %s", name, got, why, c.want)
		}
	}
}

// finishWith completes and lets the verification return code.
func finishWith(t *testing.T, task Task, code int) Task {
	t.Helper()
	task = answer(t, task, Action{Kind: ActComplete, Summary: "done", Evidence: raw(`"counted"`)})
	c := Next(task).(CheckArtifacts)
	if len(c.Paths) != 1 || c.Paths[0] != "out/n" {
		t.Fatalf("the declared output must be checked, got %v", c.Paths)
	}
	task = settlePure(t, must(t, task, ev(EvGateChecked, GateChecked{Step: c.Step})))
	id := Next(task).(StartTool).Call.CallID
	if _, err := Apply(task, ev(EvTaskCompleted, Completed{Summary: "done", Evidence: raw(`"x"`)})); err == nil {
		t.Fatal("completed without verification")
	}
	return settlePure(t, must(t, task, ev(EvToolStarted, ToolStarted{CallID: id}), ev(EvToolFinished, ToolFinished{CallID: id, State: "done", ExitCode: code})))
}

func TestTwoFailuresMoveUpATierNeverBack(t *testing.T) {
	task := begin(t, brief())
	var tiers []string
	for task.State == StateRunning {
		tiers = append(tiers, task.Tier)
		task = finishWith(t, task, 1)
	}
	if got := strings.Join(tiers, " "); got != "helpers helpers orchestrator orchestrator deep deep" {
		t.Fatal(got)
	}
	if task.Reason != ReasonFailures || task.Escalations != 2 {
		t.Fatalf("%s, %d escalations", task.Reason, task.Escalations)
	}
	if ok := finishWith(t, begin(t, brief()), 0); ok.State != StateDone {
		t.Fatalf("%s %s", ok.State, ok.Reason)
	}
}

// A provider that refuses would refuse again: a person decides, and a retry asks
// the same step once more.
func TestAProviderRefusalGoesToAPerson(t *testing.T) {
	task := answer(t, begin(t, brief()), Action{Kind: ActRefused, Reason: "I cannot help with that."})
	if task.State != StateBlocked || task.Reason != ReasonProvider || task.Detail != "I cannot help with that." || task.Tier != TierHelpers {
		t.Fatalf("%s %s %q at %s", task.State, task.Reason, task.Detail, task.Tier)
	}
	if task.Refusals != 0 || task.Failures != 0 || task.Steps[0].Errors != 0 || task.Escalations != 0 {
		t.Fatalf("it counted as a failed try: %+v", task)
	}
	task = must(t, task, ev(EvTaskResolved, Resolved{Decision: ResolveRetry, By: "ada"}))
	req, ok := Next(task).(CallModel)
	if task.State != StateRunning || !ok || req.Request.Step != 1 || req.Request.Attempt != 2 || task.Tier != TierHelpers {
		t.Fatalf("%s %#v", task.State, Next(task))
	}
	if task = finishWith(t, task, 0); task.State != StateDone {
		t.Fatalf("%s %s", task.State, task.Reason)
	}
}

func TestLocalAmbiguityGoesUpThenToAPerson(t *testing.T) {
	stuck := Action{Kind: ActBlocked, Reason: "which files?"}
	task := answer(t, begin(t, brief()), stuck)
	if task.State != StateRunning || task.Tier != TierOrchestrator {
		t.Fatalf("%s at %s", task.State, task.Tier)
	}
	task = answer(t, task, stuck)
	if task.State != StateBlocked || task.Reason != ReasonWorker {
		t.Fatalf("%s %s", task.State, task.Reason)
	}
	task = must(t, task, ev(EvTaskResolved, Resolved{Decision: ResolveRetry, By: "ada", Note: "a.txt"}))
	if task.State != StateRunning || task.Tier != TierOrchestrator || !strings.Contains(task.Prior[1], "a.txt") {
		t.Fatalf("%+v", task)
	}
}

func TestBudgetStopsBeforeTheNextCall(t *testing.T) {
	sp := brief()
	sp.Budget.MaxTokens = 100
	task := begin(t, sp)
	req := Next(task).(CallModel).Request
	task = must(t, task, ev(EvModelRequested, req), ev(EvModelFailed, ModelFailed{Step: 1, Attempt: 1, Usage: Usage{TokensOut: 100}}))
	if task = settlePure(t, task); task.Reason != ReasonBudget {
		t.Fatalf("%s %s", task.State, task.Reason)
	}
	if _, err := Apply(task, ev(EvTaskResolved, Resolved{Decision: ResolveRetry})); err == nil {
		t.Fatal("a spent budget was retried")
	}
}

func TestToolsNeedAGrant(t *testing.T) {
	shell := Action{Kind: ActTool, Tool: "shell", Input: raw(`{"command":"x"}`)}
	sp := brief()
	sp.Capabilities = []string{"read"}
	if task := answer(t, begin(t, sp), shell); task.Refusals != 1 || task.Steps[0].Call != nil {
		t.Fatal("shell ran without the work grant")
	}
	sp = brief()
	sp.Tier = TierOrchestrator
	sp.SetLead(true)
	if task := answer(t, begin(t, sp), shell); task.Refusals != 1 {
		t.Fatal("a lead task got a shell")
	}
	if task := answer(t, begin(t, brief()), Action{Kind: ActTool, Tool: "delegate", Input: raw(`{}`)}); task.Refusals != 1 {
		t.Fatal("a local worker delegated")
	}
}

// Seen live on a local model: "removed all files", with a listing it made up.
func TestASmallModelCannotReportACommandItDidNotRun(t *testing.T) {
	lie := Action{Kind: ActComplete, Summary: "Removed them", Evidence: raw(`{"command":"rm -rf d/* && ls d","result":"total 0"}`)}
	for tier, refused := range map[string]bool{TierHelpers: true, TierSmall: true, TierOrchestrator: false} {
		task := started(t)
		task.Tier, task.Spec.Verification = tier, "$ test -d d"
		task = answer(t, task, lie)
		if got := task.Refusals > 0; got != refused {
			t.Errorf("%s: refused %v, %+v", tier, got, Next(task))
		}
		task = started(t)
		task.Tier, task.Spec.Verification = tier, "$ test -d d"
		if task = answer(t, task, Action{Kind: ActComplete, Summary: "Looked", Evidence: raw(`{"command":"test -d d","result":"exit 0"}`)}); task.Refusals > 0 {
			t.Errorf("%s: naming the check that runs next was refused", tier)
		}
	}
}

func TestEvidenceIsComparedWithWhatRan(t *testing.T) {
	ran := func(cmd, state string) Step {
		in, _ := json.Marshal(map[string]string{"command": cmd})
		return Step{Call: &Call{ToolRequested: ToolRequested{Tool: "shell", Input: in}, Result: &ToolFinished{State: state}}}
	}
	for name, c := range map[string]struct {
		evidence string
		flagged  bool
	}{
		"ran":              {`{"command":"wc -l  a.txt","result":"3"}`, false},
		"part of it":       {`{"command":"wc -l","result":"3"}`, false},
		"more around it":   {`{"command":"wc -l a.txt && echo ok","result":"3 ok"}`, false},
		"never ran":        {`{"command":"cat sum.txt","result":"2100"}`, true},
		"denied":           {`{"command":"git push","result":"pushed"}`, true},
		"left a flag out":  {`{"command":"curl -X POST --data @a.txt http://x.test/in","result":"200"}`, false},
		"wrote dots":       {`{"command":"cat > b.txt ...; head -3 b.txt","result":"ok"}`, false},
		"two that ran":     {`{"command":"wc -l a.txt; head -3 b.txt","result":"3"}`, false},
		"wrote, not read":  {`{"command":"cat b.txt","result":"2100"}`, true},
		"one did not run":  {`{"command":"head -3 b.txt; tail -3 b.txt","result":"3"}`, true},
		"another address":  {`{"command":"curl -X POST http://y.test/in","result":"200"}`, true},
		"only its program": {`{"command":"curl ...","result":"200"}`, true},
		"lost a backslash": {`{"command":"sed 's/.*n=([0-9]*).*/1/' a.txt > c.txt","result":"ok"}`, false},
		"another pattern":  {`{"command":"sed 's/.*m=([0-9]*).*/1/' a.txt > c.txt","result":"ok"}`, true},
		"told, not run":    {`{"command":"wc -l a.txt; then tail -3 b.txt","result":"3"}`, true},
		"never deleted":    {`{"command":"rm -rf d && wc -l a.txt","result":"gone"}`, true},
		"another spacing":  {`{"command":"cat > b.txt << 'E' ... E; head -3 b.txt","result":"ok"}`, false},
		"names none":       {`{"result":"3 lines"}`, false},
		"text":             {`"counted"`, false},
	} {
		task := Task{Steps: []Step{ran("wc -l a.txt", "done"), ran("git push", DeniedState), ran("curl -sS -X POST -H \"A: b\" --data @a.txt http://x.test/in", "done"),
			ran(`sed 's/.*n=\([0-9]*\).*/\1/' a.txt > c.txt && cat c.txt`, "done"), ran("cat > b.txt <<'E'\nx\nE\nhead -3 b.txt", "done")}, Result: &Completed{Evidence: raw(c.evidence)}}
		if got := Unconfirmed(task); (got != "") != c.flagged {
			t.Errorf("%s: %q", name, got)
		}
	}
}

// The same call with the same result, over and over: the harness stops running it, and
// a local task then goes up a tier instead of using up its steps.
func TestAStuckModelIsStopped(t *testing.T) {
	look := Action{Kind: ActTool, Tool: "shell", Input: raw(`{"command":"cat a.txt"}`)}
	other := Action{Kind: ActTool, Tool: "shell", Input: raw(`{"command":"cat b.txt"}`)}
	run := func(task Task, a Action, out string) Task {
		t.Helper()
		task = answer(t, task, a)
		if s := task.Steps[len(task.Steps)-1]; s.Refused != nil {
			return task
		}
		in, ok := Next(task).(StartTool)
		if !ok {
			t.Fatalf("%T", Next(task))
		}
		return settlePure(t, must(t, task, ev(EvToolStarted, ToolStarted{CallID: in.Call.CallID, Hand: "h"}),
			ev(EvToolFinished, ToolFinished{CallID: in.Call.CallID, State: "done", Output: out, OutputSize: int64(len(out))})))
	}
	task := begin(t, brief())
	for range MaxRepeats {
		task = run(task, look, "same")
	}
	if task.Refusals != 0 {
		t.Fatal("refused too early")
	}
	task = run(task, look, "same")
	if task.Refusals != 1 || !strings.Contains(strings.Join(task.Steps[MaxRepeats].Refused, ""), "same result") {
		t.Fatalf("%d refusals", task.Refusals)
	}
	// Being refused does not clear the count, doing something else does.
	if x := run(task, look, "same"); x.Refusals != 2 {
		t.Fatalf("%d refusals", x.Refusals)
	}
	if x := run(run(task, other, "b"), look, "same"); x.Refusals != 1 {
		t.Fatalf("%d refusals after something else", x.Refusals)
	}
	// A long result names the file with its full text, which is another one each time.
	task = begin(t, brief())
	for range MaxRepeats + 1 {
		id := CallID(task.ID, len(task.Steps)+1, 1, look.Tool, look.Input)
		task = run(task, look, "start\n[... the middle is left out ...]\nend\n[All of it is in the file "+OutputPath(id)+". Use grep -n WORD "+OutputPath(id)+"]")
	}
	if task.Refusals != 1 {
		t.Fatalf("%d refusals of the same long result", task.Refusals)
	}
	// Watching something that changes is not being stuck.
	task = begin(t, brief())
	for i := range 3 * MaxRepeats {
		task = run(task, look, fmt.Sprint(i))
	}
	if task.Refusals != 0 {
		t.Fatal("refused a call whose result changed")
	}
}
