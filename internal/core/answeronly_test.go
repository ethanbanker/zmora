package core

import (
	"strings"
	"testing"
)

func readOnlyStarted(t *testing.T, mutate func(*Spec)) Task {
	t.Helper()
	sp := Spec{Goal: "g", Brief: "b", Scope: []string{"."}, Output: ReadOnly,
		Verification: "by eye", Capabilities: []string{"read"}}
	if mutate != nil {
		mutate(&sp)
	}
	return must(t, Task{}, ev(EvTaskCreated, sp), ev(EvTaskDispatched, struct{}{}))
}

// A read-only task answered from the brief alone completes on its summary:
// no command was run, so no command evidence can be demanded.
func TestAnswerOnlyCompletesWithoutEvidence(t *testing.T) {
	task := answer(t, readOnlyStarted(t, nil),
		Action{Kind: ActComplete, Summary: `{"v":300}`})
	if task.Refusals != 0 {
		t.Fatalf("answer-only completion refused: %v", task.Refused)
	}
	if _, ok := Next(task).(CheckArtifacts); !ok {
		t.Fatalf("want artifact check, got %T", Next(task))
	}
	task = settlePure(t, must(t, task, ev(EvGateChecked, GateChecked{Step: 1})))
	if task.State != StateDone || task.Result.Summary != `{"v":300}` {
		t.Fatalf("got %s %+v", task.State, task.Result)
	}
}

// The exemption is narrow: anything that makes an action claim keeps the
// evidence gate in full.
func TestAnswerOnlyExemptionIsNarrow(t *testing.T) {
	a := Action{Kind: ActComplete, Summary: "done"}
	cases := map[string]func(*Task){
		"writable output": func(tk *Task) { tk.Spec.Output = "out.txt" },
		"verification command": func(tk *Task) {
			tk.Spec.Verification = "$ true"
		},
		"skill evidence fields": func(tk *Task) {
			tk.Spec.EvidenceFields = []string{"command"}
		},
		"own copy": func(tk *Task) { tk.Spec.OwnCopy = true },
		"external": func(tk *Task) { tk.Spec.External = true },
		"tool used": func(tk *Task) {
			tk.Steps = append(tk.Steps, Step{N: 1, Call: &Call{Tool: "shell"}})
		},
		"delegated": func(tk *Task) {
			tk.Steps = append(tk.Steps, Step{N: 1, Children: []Child{{ID: "t_2"}}})
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			task := readOnlyStarted(t, nil)
			mutate(&task)
			if AnswerOnly(task, a) {
				t.Fatal("exempt, want gate")
			}
			if r := completionProblems(task, a); !strings.Contains(strings.Join(r, ";"), "evidence: missing") {
				t.Fatalf("problems %v, want evidence missing", r)
			}
		})
	}
	t.Run("artifacts claimed", func(t *testing.T) {
		task := readOnlyStarted(t, nil)
		claim := Action{Kind: ActComplete, Summary: "done", Artifacts: []string{"x.txt"}}
		if AnswerOnly(task, claim) {
			t.Fatal("exempt, want gate")
		}
	})
	t.Run("summary still required", func(t *testing.T) {
		task := readOnlyStarted(t, nil)
		if r := completionProblems(task, Action{Kind: ActComplete}); len(r) != 1 {
			t.Fatalf("problems %v, want only summary missing", r)
		}
	})
}
