package core

import (
	"encoding/json"
	"strings"
	"testing"
)

// The external question fold, live and on replay: claim, ask
// (needs_person), the person answers, claim again, complete. The
// question and answer stay in Prior for the inbox to show.
func TestExternalQuestionFold(t *testing.T) {
	ev := func(typ string, payload any) Event {
		b, _ := json.Marshal(payload)
		return Event{TS: "2027-01-02T00:00:00Z", Profile: "ada", TaskID: "t_1", Type: typ, Payload: b}
	}
	seq := []Event{
		ev(EvTaskCreated, Spec{Goal: "paint", Brief: "paint it", External: true,
			Agent: &ByAgent{ID: "duet", Name: "duet", External: true}}),
		ev(EvTaskClaimed, Claim{By: "duet", Name: "duet", Until: "2027-01-02T00:15:00Z"}),
		ev(EvTaskBlocked, Blocked{Reason: ReasonPerson, Detail: "Which colour?",
			Choices: Choices{{Label: "Blue"}, {Label: "Red"}}}),
		// Renewing the claim while asking keeps the question open.
		ev(EvTaskClaimed, Claim{By: "duet", Name: "duet", Until: "2027-01-02T00:30:00Z"}),
		ev(EvTaskResolved, Resolved{Decision: ResolveRetry, By: "ada", Note: "Blue"}),
		ev(EvTaskClaimed, Claim{By: "duet", Name: "duet", Until: "2027-01-02T01:00:00Z"}),
		ev(EvTaskCompleted, Completed{Summary: "Painted blue.", Evidence: json.RawMessage(`{}`)}),
	}
	for _, fold := range []struct {
		name string
		fn   func(Task, Event) (Task, error)
	}{{"apply", Apply}, {"replay", Replay}} {
		var task Task
		var err error
		for i, e := range seq {
			if task, err = fold.fn(task, e); err != nil {
				t.Fatalf("%s step %d (%s): %v", fold.name, i, e.Type, err)
			}
			switch i {
			case 2, 3:
				if task.State != StateBlocked || task.Reason != ReasonPerson || task.Claim == nil {
					t.Fatalf("%s asking: %q %q claim=%+v", fold.name, task.State, task.Reason, task.Claim)
				}
				if !Settled(task) || escalateTo(task) != "" || CanRaise(task) {
					t.Fatalf("%s asking settled/escalate/raise: %v %q %v",
						fold.name, Settled(task), escalateTo(task), CanRaise(task))
				}
			case 4:
				if task.State != StateQueued || task.Claim != nil || len(task.Prior) != 1 ||
					!strings.Contains(task.Prior[0], "Which colour?") ||
					!strings.Contains(task.Prior[0], "answered: Blue") {
					t.Fatalf("%s answered: %q claim=%+v prior=%v", fold.name, task.State, task.Claim, task.Prior)
				}
			}
		}
		if task.State != StateDone || task.Result == nil || task.Result.Summary != "Painted blue." {
			t.Fatalf("%s end: %q %+v", fold.name, task.State, task.Result)
		}
	}
	// An external task stops for no other reason, and an answer with
	// no question open is refused.
	var task Task
	for _, e := range seq[:2] {
		var err error
		if task, err = Apply(task, e); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Apply(task, ev(EvTaskBlocked, Blocked{Reason: ReasonWorker, Detail: "stuck"})); err == nil {
		t.Fatal("external task blocked for a worker reason")
	}
	if _, err := Apply(task, ev(EvTaskResolved, Resolved{Decision: ResolveRetry, By: "ada", Note: "x"})); err == nil {
		t.Fatal("answer accepted with no question open")
	}
	// The notice reaches the person even for a delegated child.
	child := task
	child.Spec.ParentID = "t_parent"
	n, ok := NoticeFor(ev(EvTaskBlocked, Blocked{Reason: ReasonPerson, Detail: "Which colour?"}), child)
	if !ok || !strings.Contains(n.Text, "@duet needs you: Which colour?") {
		t.Fatalf("notice: %v %q", ok, n.Text)
	}
}
