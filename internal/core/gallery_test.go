package core

import (
	"strings"
	"testing"
)

func galleryTask() Task {
	rows := []string{
		"Dog one | https://example.com/t1.jpg | https://example.com/f1.jpg?ixid=AAA | https://example.com/p1 | Ann",
		"Collage dogs | https://example.com/t2.jpg | https://example.com/f2.jpg | https://example.com/p2 | Bob",
		"Dog three | https://example.com/t3.jpg | https://example.com/f3.jpg | https://example.com/p3 | Cat",
		"Dog four | https://example.com/t4.jpg | https://example.com/f4.jpg | https://example.com/p4 | Dan",
	}
	return Task{
		Spec: Spec{Goal: "8 varied dog photos as a gallery block", Brief: "Return: [[gallery]]", Output: ReadOnly},
		Steps: []Step{{N: 1, Call: &Call{
			ToolRequested: ToolRequested{Tool: "image_search"},
			Result:        &ToolFinished{State: "done", Output: "4 pictures\n\n```gallery\ndogs | 4 pictures\n" + strings.Join(rows, "\n") + "\n```"},
		}}},
	}
}

func TestGalleryPlaceholderDropBackfills(t *testing.T) {
	got := PresentedAction(galleryTask(), Action{Kind: ActComplete,
		Summary: "Here you go.\n\n[[gallery:drop=2;count=3]]", Artifacts: []string{"gallery"}})
	for _, want := range []string{"dogs | 3 pictures", "Dog one", "Dog three", "Dog four"} {
		if !strings.Contains(got.Summary, want) {
			t.Errorf("missing %q in %s", want, got.Summary)
		}
	}
	if strings.Contains(got.Summary, "Collage") || strings.Contains(got.Summary, "[[gallery") {
		t.Errorf("drop/placeholder leaked: %s", got.Summary)
	}
	if len(got.Artifacts) != 0 {
		t.Errorf("gallery artifact kept: %v", got.Artifacts)
	}
	if emptyJSON(got.Evidence) {
		t.Error("harness evidence not supplied")
	}
}

func TestGalleryCanonicalisesRecopiedRow(t *testing.T) {
	summary := "```gallery\ndogs | 1 pictures\nDog one | https://example.com/t1.jpg | https://example.com/f1.jpg?ixid=SHORT | https://example.com/p1 | Ann\n```"
	got := PresentedAction(galleryTask(), Action{Kind: ActComplete, Summary: summary})
	if !strings.Contains(got.Summary, "ixid=AAA") || strings.Contains(got.Summary, "SHORT") {
		t.Errorf("row not canonicalised: %s", got.Summary)
	}
}

func TestCheckerKeepDropNoGalleryGate(t *testing.T) {
	sp := Spec{Goal: "Independent check of dog photo search results",
		Brief:  "Return: each result keep or drop with a reason. No gallery.",
		Output: ReadOnly, Verification: "Every result has a keep or drop mark"}
	if !CheckerReport(sp) {
		t.Fatal("checker not recognised")
	}
	task := galleryTask()
	task.Spec = sp
	got := PresentedAction(task, Action{Kind: ActComplete,
		Summary: "KEEP Dog one\nDROP Collage dogs — collage", Artifacts: []string{"gallery"}})
	if strings.Contains(got.Summary, "```gallery") {
		t.Errorf("gallery forced into checker report: %s", got.Summary)
	}
	if len(got.Artifacts) != 0 {
		t.Errorf("gallery artifact kept for checker: %v", got.Artifacts)
	}
}

func TestGalleryPlaceholderFromChildMerge(t *testing.T) {
	child := PresentedAction(galleryTask(), Action{Kind: ActComplete, Summary: "[[gallery]]"})
	parent := Task{Spec: Spec{Goal: "Show me pictures of dogs", Output: "."},
		Steps: []Step{{N: 1, Returned: []ChildResult{{Summary: child.Summary}}}}}
	got := PresentedAction(parent, Action{Kind: ActComplete,
		Summary: "Here are some dogs.\n\n[[gallery:drop=2;count=3]]"})
	if !strings.Contains(got.Summary, "Dog four") || strings.Contains(got.Summary, "Collage") {
		t.Errorf("parent merge/backfill failed: %s", got.Summary)
	}
}

func TestJudgeRoundsCap(t *testing.T) {
	task := galleryTask()
	task.State, task.Tier, task.Judged = StateRunning, TierHelpers, true
	task.Asides = map[string]Aside{
		"judge/2": {Done: true, Pass: false, Used: "bad row"},
		"judge/3": {Done: true, Pass: false, Used: "still bad"},
	}
	task.Steps = append(task.Steps, Step{N: 4, Response: &ModelResponded{Action: Action{
		Kind: ActComplete, Summary: "[[gallery:count=3]]"}}})
	in := Next(task)
	emit, ok := in.(Emit)
	if !ok || emit.Type != EvTaskBlocked {
		t.Fatalf("third judge round not capped: %T %+v", in, in)
	}
	if b := emit.Payload.(Blocked); b.Reason != ReasonJudge || !strings.Contains(b.Detail, "merge") {
		t.Errorf("cap block = %+v", b)
	}
}
