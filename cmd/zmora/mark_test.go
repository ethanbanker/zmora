package main

import (
	"net/url"
	"strings"
	"testing"

	"zmora/internal/core"
)

func TestAnAnswerIsMarked(t *testing.T) {
	r := newPhase2(t)
	p := r.signIn()
	first := r.settled(p.said(nil, turnsJSON(answer("The Kestrel lighthouse tower at Westhaven is 90 m high."))).ID)
	recalled := func() string {
		return core.Reminder(r.settled(p.said(nil, turnsJSON(answer("How high the Kestrel lighthouse tower at Westhaven is, I do not know."))).ID))
	}
	if got := recalled(); !strings.Contains(got, "90 m high") {
		t.Fatalf("a later task does not recall it at all: %q", got)
	}
	mark := func(m string) (int, string) {
		return p.post("/tasks/"+first.ID+"/mark", url.Values{"mark": {m}, "from": {"chat"}})
	}
	if code, page := mark("wrong"); code != 200 || !strings.Contains(page, `value="wrong" aria-pressed="true"`) || !strings.Contains(page, "Say below what was wrong") {
		t.Fatalf("%d %s", code, words(page))
	}
	if got := recalled(); strings.Contains(got, "90 m high") {
		t.Errorf("a wrong answer is recalled: %q", got)
	}
	next := r.settled(p.said(&first, turnsJSON(answer("It is 96 m."))).ID)
	if !strings.Contains(next.Spec.Brief, "THEY MARKED THAT ANSWER AS WRONG") {
		t.Errorf("the next answer does not know: %s", next.Spec.Brief)
	}
	if page := p.get("/costs"); !strings.Contains(page, `id="marks"`) || !strings.Contains(page, `data-l="Wrong">1<`) {
		t.Error("Costs does not show it")
	}
	if page := p.get("/tasks/" + first.ID); !strings.Contains(page, "said the answer was wrong") {
		t.Error("the task does not say so")
	}
	// The same again takes it back, and the other one takes its place.
	mark("wrong")
	if x := r.settled(first.ID); x.Marked != nil {
		t.Errorf("%+v", x.Marked)
	}
	mark("right")
	if x := r.settled(first.ID); x.Marked == nil || x.Marked.Mark != core.MarkRight || x.Marked.Model == "" || x.State != core.StateDone {
		t.Errorf("%+v", x.Marked)
	}
	if code, _ := mark("perhaps"); code == 200 {
		t.Error("any word is taken as a mark")
	}
	if code, _ := r.stranger().post("/tasks/"+first.ID+"/mark", url.Values{"mark": {"wrong"}}); code == 200 {
		t.Error("a stranger can mark it")
	}
	if x := r.settled(first.ID); x.Marked == nil || x.Marked.Mark != core.MarkRight {
		t.Errorf("%+v", x.Marked)
	}
}
