package core

import (
	"encoding/json"
	"strings"
	"testing"
)

func answerSlice(mut func(*Spec)) Task {
	sp := Spec{ParentID: "p1", Goal: "extract the value", Tier: TierSmall,
		Brief: "The record is {\"v\": 300}. Report v.", Scope: []string{"."},
		Output: ReadOnly, Verification: "the summary is the value",
		Capabilities: []string{"read", "work"}, AnswerOnly: true, AnswerFormat: "json"}
	if mut != nil {
		mut(&sp)
	}
	return Task{ID: "t1", Profile: "ada", Tier: TierSmall, Spec: Normalize(sp)}
}

// An answer-only slice holds no tools at all: not offered, not run, and
// delegate is refused with the contract in words. This is the Jan 1
// fanout failure — prose said no tools, the tool list said otherwise.
func TestAnswerOnlyHoldsNoTools(t *testing.T) {
	task := answerSlice(nil)
	if !AnswerOnlyWork(task) {
		t.Fatal("explicit answer_only not recognised")
	}
	if got := ToolsFor(task); len(got) != 0 {
		t.Fatalf("ToolsFor = %v, want none", got)
	}
	for _, tool := range []string{"shell", "delegate", "file_read", "web_get"} {
		if msg := ToolProblem(task, tool); !strings.Contains(msg, "answer-only") {
			t.Errorf("ToolProblem(%s) = %q, want the answer-only contract", tool, msg)
		}
	}
	if caps := task.Spec.Capabilities; len(caps) != 1 || caps[0] != "read" {
		t.Errorf("capabilities = %v, want [read] after Normalize", caps)
	}
	if !task.Spec.ChangesNothing {
		t.Error("answer-only must change nothing")
	}
}

// A small/helpers brief that says no tools in words is taken at its
// word, so existing fanout briefs are gated without being rewritten.
// Anything that might genuinely need a tool is not inferred.
func TestAnswerOnlyInferredFromNoToolsBrief(t *testing.T) {
	base := func(mut func(*Spec)) Task {
		return answerSlice(func(sp *Spec) {
			sp.AnswerOnly, sp.AnswerFormat = false, ""
			sp.Brief = "No tools. Answer from the brief: the value is 300."
			if mut != nil {
				mut(sp)
			}
		})
	}
	if !AnswerOnlyWork(base(nil)) {
		t.Error("no-tools small slice not inferred answer-only")
	}
	cases := map[string]func(*Spec){
		"orchestrator tier": func(sp *Spec) { sp.Tier = TierOrchestrator },
		"chat":              func(sp *Spec) { sp.Chat = true },
		"top level":         func(sp *Spec) { sp.ParentID = "" },
		"writable":          func(sp *Spec) { sp.Output = "out.txt" },
		"verify command":    func(sp *Spec) { sp.Verification = "$ true" },
		"attached":          func(sp *Spec) { sp.Attached = []Attached{{Name: "a.txt"}} },
		"notes":             func(sp *Spec) { sp.Notes = []string{"n"} },
		"skills":            func(sp *Spec) { sp.Skills = []string{"s"} },
		"evidence fields":   func(sp *Spec) { sp.EvidenceFields = []string{"command"} },
		"no such words":     func(sp *Spec) { sp.Brief = "Read the record and report v." },
	}
	for name, mut := range cases {
		task := base(mut)
		if name == "orchestrator tier" {
			task.Tier = TierOrchestrator
		}
		if AnswerOnlyWork(task) {
			t.Errorf("%s: inferred answer-only, want not", name)
		}
	}
}

// The format contract is checked by the harness where it can be:
// json must parse, artifacts are refused, and a good slice completes
// on its summary alone (the v0.2.49 exemption, now reachable because
// no tool use can lose it).
func TestAnswerOnlyFormatContract(t *testing.T) {
	task := answerSlice(nil)
	if r := completionProblems(task, Action{Kind: ActComplete, Summary: `{"v":300}`}); len(r) != 0 {
		t.Errorf("good json slice refused: %v", r)
	}
	if r := completionProblems(task, Action{Kind: ActComplete, Summary: "v is 300"}); !strings.Contains(strings.Join(r, ";"), "not valid json") {
		t.Errorf("prose summary problems = %v, want json format refusal", r)
	}
	if r := completionProblems(task, Action{Kind: ActComplete, Summary: `{"v":300}`, Artifacts: []string{"x.txt"}}); !strings.Contains(strings.Join(r, ";"), "makes no files") {
		t.Errorf("artifact problems = %v, want artifacts refused", r)
	}
	// A non-json format is the parent's to check, not a harness refusal.
	other := answerSlice(func(sp *Spec) { sp.AnswerFormat = "one line: name | value" })
	if r := completionProblems(other, Action{Kind: ActComplete, Summary: "v | 300"}); len(r) != 0 {
		t.Errorf("free-format slice refused: %v", r)
	}
}

// Routing and escalation: an answer-only slice starts small and never
// becomes orchestrator work by itself.
func TestAnswerOnlyRoutesSmallAndNeverEscalates(t *testing.T) {
	sp := Normalize(Spec{Goal: "g", Brief: "b", Tier: TierAuto, Scope: []string{"."},
		Output: ReadOnly, Verification: "by eye", AnswerOnly: true})
	if tier, _ := Route(sp); tier != TierSmall {
		t.Errorf("answer-only auto route = %s, want small", tier)
	}
	for _, reason := range []string{ReasonRefusals, ReasonFailures, ReasonWorker, ReasonOutgrown} {
		task := answerSlice(nil)
		task.State, task.Reason = StateBlocked, reason
		if to := escalateTo(task); to != "" {
			t.Errorf("answer-only %s escalates to %s, want parent decides", reason, to)
		}
	}
	// The same shape without the contract still escalates as before.
	task := answerSlice(func(sp *Spec) { sp.AnswerOnly = false })
	task.State, task.Reason = StateBlocked, ReasonRefusals
	if to := escalateTo(task); to != TierOrchestrator {
		t.Errorf("plain small slice escalates to %q, want orchestrator (unchanged)", to)
	}
}

// The brief fields parse, and contradictions are refused at brief time.
func TestAnswerOnlyBriefParsingAndValidation(t *testing.T) {
	raw := json.RawMessage(`{"goal":"g","brief":"b","tier":"small","scope":["."],"output":"read-only","verification":"by eye","capabilities":["read"],"answer_only":true,"answer_format":"json"}`)
	sp, bad := ParseBrief(raw)
	if len(bad) != 0 || !sp.AnswerOnly || sp.AnswerFormat != "json" {
		t.Fatalf("ParseBrief = %+v %v", sp, bad)
	}
	if bad := Validate(Normalize(sp), false); len(bad) != 0 {
		t.Fatalf("valid answer-only brief refused: %v", bad)
	}
	for name, mut := range map[string]func(*Spec){
		"writable":       func(sp *Spec) { sp.Output = "out.txt" },
		"verify command": func(sp *Spec) { sp.Verification = "$ true" },
		"format alone":   func(sp *Spec) { sp.AnswerOnly = false },
		"long format":    func(sp *Spec) { sp.AnswerFormat = strings.Repeat("x", 501) },
	} {
		bad := sp
		mut(&bad)
		if problems := Validate(Normalize(bad), false); len(problems) == 0 {
			t.Errorf("%s: Validate passed, want refusal", name)
		}
	}
}
