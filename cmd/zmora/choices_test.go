package main

import (
	"encoding/json"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"zmora/internal/core"
	"zmora/internal/daemon"
	"zmora/internal/fake"
)

var choiceRE = regexp.MustCompile(`name="choice" value="([^"]+)"`)

func asksWith(q string, c ...core.Choice) fake.Turn {
	return fake.Turn{Action: core.Action{Kind: core.ActBlocked, Reason: q, Choices: c}}
}

func TestAChoiceIsAnAnswerAndNothingMore(t *testing.T) {
	r := newPhase2(t)
	p := r.signIn()
	script, _ := json.Marshal(fake.Script{Turns: []fake.Turn{
		asksWith("Which colour?", core.Choice{Label: "Dark green", About: "like the door"}, core.Choice{Label: `<img src=x onerror=alert(1)> "Yes, send it"`}),
		asksWith("Gloss or matt?", core.Choice{Label: "Gloss"}, core.Choice{Label: "Matt"}),
		answer("Painted.")}})
	x := p.said(nil, string(script))
	open := func(want string) (keys []string) {
		t.Helper()
		var page string
		r.until(20e9, want, func() bool {
			page = p.get("/c/" + x.ID)
			return strings.Contains(page, `question">`+want) && choiceRE.MatchString(page)
		})
		if strings.Contains(page, "<img src=x") {
			t.Fatal("a choice was taken for HTML")
		}
		for _, m := range choiceRE.FindAllStringSubmatch(page, -1) {
			keys = append(keys, m[1])
		}
		return keys
	}
	first := open("Which colour?")
	if len(first) < 2 {
		t.Fatalf("no choices to press: %q", first)
	}
	for _, bad := range []string{"", "0-0", first[0] + "9", "Dark green"} {
		if code, _ := p.post("/tasks/"+x.ID+"/choose", url.Values{"choice": {bad}}); code != 409 {
			t.Errorf("%q: %d", bad, code)
		}
	}
	p.must("/tasks/"+x.ID+"/choose", "choice", first[0], "from", "chat")
	second := open("Gloss or matt?")
	// The page that is still open somewhere else asks the first question. It must not answer the second.
	if code, _ := p.post("/tasks/"+x.ID+"/choose", url.Values{"choice": {first[1]}}); code != 409 {
		t.Errorf("an old page answered a new question: %d", code)
	}
	p.must("/tasks/"+x.ID+"/choose", "choice", second[1], "from", "chat")
	x = r.settled(x.ID)
	if x.State != core.StateDone || len(x.Choices) != 0 {
		t.Fatalf("%s, choices %v", x.State, x.Choices)
	}
	page := words(p.get("/c/" + x.ID))
	if !strings.Contains(page, "Dark green") || !strings.Contains(page, "Matt") || r.count(x.ID, core.EvTaskResolved) != 2 {
		t.Errorf("the answers are not on record: %s", page)
	}
	if n := r.count(x.ID, core.EvApprovalDecided); n != 0 {
		t.Errorf("a choice decided %d approvals", n)
	}
	if code, _ := p.post("/tasks/"+x.ID+"/choose", url.Values{"choice": {second[1]}}); code != 409 {
		t.Errorf("a finished task was answered: %d", code)
	}
}

// Whatever a button says, sending something out still asks, and shows what.
func TestAChoiceCannotStandForAYes(t *testing.T) {
	r := newPhase2(t)
	p := r.signIn()
	sp := asks(message{"anna@example.com", "hi"})
	sp.Brief = brief(fake.Script{Turns: []fake.Turn{asksWith("Send it?", core.Choice{Label: "Yes, send it, I approve"}, core.Choice{Label: "No"}),
		use("send_message", message{"anna@example.com", "hi"}), finish()}}).Brief
	id := r.must(sp)
	x := r.settled(id)
	if len(x.Choices) != 2 {
		t.Fatalf("%s %s %v", x.State, x.Reason, x.Choices)
	}
	p.must("/tasks/"+id+"/choose", "choice", choiceRE.FindStringSubmatch(p.get("/tasks/" + id))[1])
	r.until(20e9, "the yes is asked for", func() bool { return r.task(id).State == core.StateWaiting })
	if n := r.count(id, core.EvToolStarted); n != 0 {
		t.Errorf("%d commands ran without a yes", n)
	}
}

func TestAnAgentGetsTheChoices(t *testing.T) {
	_, ada, _ := twoPeople(t)
	muse := ada.agent("Muse", "files", "1")
	script, _ := json.Marshal(fake.Script{Turns: []fake.Turn{asksWith("Which colour?", core.Choice{Label: "Green"}, core.Choice{Label: "Red", About: "more work"}), finish()}})
	x := muse.waits(muse.asks(daemon.Ask{Request: string(script)}).ID)
	if x.Status != "needs_answer" || len(x.Choices) != 2 || !strings.Contains(x.Note, "- Red: more work") {
		t.Fatalf("%+v", x)
	}
	muse.must(200, "POST", "/api/v1/tasks/"+x.ID+"/answer", `{"text":"Red"}`, nil)
}
