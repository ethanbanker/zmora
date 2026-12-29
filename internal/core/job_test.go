package core

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestJobAnswersAreCheckedAgainstTheRecords(t *testing.T) {
	j := Job{Kind: JobFacts, Items: []JobItem{{ID: "r1", Ref: "ep_1", Text: "Move the database: done. The staging `database` port is now 5433, on db2.example."}, {ID: "r2", Ref: "ep_2", Text: "Tidy up: done."}}}
	ok := func() (*FoundFact, FactsAnswer) {
		a := FactsAnswer{"r1": {HoldsFact, []FoundFact{{"staging database port is now 5433", "The staging database listens on port 5433.", "staging database port", "5433", "agent", "done"}}}, "r2": {Holds: HoldsNothing}}
		return &a["r1"].Facts[0], a
	}
	for name, c := range map[string]struct {
		change func(*FoundFact, FactsAnswer)
		want   string
	}{
		"good":                {func(f *FoundFact, a FactsAnswer) {}, ""},
		"unsure is an answer": {func(f *FoundFact, a FactsAnswer) { a["r1"] = RecordRead{Holds: HoldsUnsure} }, ""},
		"record left out":     {func(f *FoundFact, a FactsAnswer) { delete(a, "r2") }, ""},
		"made-up record":      {func(f *FoundFact, a FactsAnswer) { a["r9"] = a["r2"] }, `"r9", which is not a record`},
		"no verdict":          {func(f *FoundFact, a FactsAnswer) { a["r2"] = RecordRead{} }, "must be fact, unsure or nothing"},
		"two verdicts":        {func(f *FoundFact, a FactsAnswer) { a["r1"] = RecordRead{HoldsNothing, a["r1"].Facts} }, "but holds says nothing"},
		"fact without one":    {func(f *FoundFact, a FactsAnswer) { a["r2"] = RecordRead{Holds: HoldsFact} }, "but there is none"},
		"too many": {func(f *FoundFact, a FactsAnswer) {
			a["r1"] = RecordRead{HoldsFact, slices.Repeat([]FoundFact{*f}, MaxFacts+1)}
		}, fmt.Sprintf("at most %d", MaxFacts)},
	} {
		f, a := ok()
		c.change(f, a)
		b, _ := json.Marshal(a)
		got := strings.Join(j.Problems(b), "; ")
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
	if len(j.Problems(nil)) == 0 || len(j.Problems([]byte(`{}`))) != 2 || len(Job{Kind: "other"}.Problems([]byte(`{}`))) == 0 {
		t.Error("an empty answer passed")
	}
}

// One bad fact does not spoil the rest: it is left out by itself.
func TestEachFactStandsOnItsRecord(t *testing.T) {
	it := JobItem{ID: "r1", Ref: "ep_1", Text: "Move the database: done. The staging `database` port is now 5433, on db2.example. Wrote notes to out/move.md", Made: []string{"out/move.md"}}
	j := Job{Kind: JobFacts, Items: []JobItem{it}}
	good := FoundFact{"staging database port is now 5433", "The staging database listens on port 5433.", "staging database port", "5433", "agent", "done"}
	for name, c := range map[string]struct {
		change func(*FoundFact)
		want   string
	}{
		"good":           {func(f *FoundFact) {}, ""},
		"joined value":   {func(f *FoundFact) { f.Value = "db2.example port 5433" }, ""},
		"made-up quote":  {func(f *FoundFact) { f.Quote = "staging database port was 5433" }, "not in the record word for word"},
		"no quote":       {func(f *FoundFact) { f.Quote = "" }, "too short"},
		"made-up value":  {func(f *FoundFact) { f.Value = "5432" }, `"5432" is in the value`},
		"added word":     {func(f *FoundFact) { f.Value = "5433 permanently" }, `"permanently" is in the value`},
		"made-up number": {func(f *FoundFact) { f.Claim = "It listens on 5432." }, `"5432" is in the claim`},
		"made-up host":   {func(f *FoundFact) { f.Claim = "The port on db3.example is 5433." }, `"db3.example" is in the claim`},
		"no subject":     {func(f *FoundFact) { f.Subject = " " }, "short subject"},
		"the outcome":    {func(f *FoundFact) { f.Value = "Done." }, "how the task went"},
		"its own file":   {func(f *FoundFact) { f.Value = "move.md" }, "how the task went"},
	} {
		bad := good
		c.change(&bad)
		b, _ := json.Marshal(FactsAnswer{"r1": {HoldsFact, []FoundFact{good, bad}}})
		r, err := j.Read(b)
		want := 1
		if c.want == "" {
			want = 2
		}
		if err != nil || len(j.Problems(b)) > 0 || len(r.Good["r1"]) != want || !strings.Contains(strings.Join(r.Dropped, ";"), c.want) {
			t.Errorf("%s: %+v %v", name, r, err)
		}
	}
}

// Evidence is kept as JSON, and a model that quotes it writes what it says.
func TestQuotesFromJSON(t *testing.T) {
	j := Job{Kind: JobFacts, Items: []JobItem{{ID: "r1", Text: `Evidence: {"note":"The \"night\" queue\nruns on port 7001"}`}}}
	b, _ := json.Marshal(FactsAnswer{"r1": {HoldsFact, []FoundFact{{"The \"night\" queue\nruns on port 7001", "The night queue runs on port 7001.", "night queue port", "7001", "agent", "done"}}}})
	if r, err := j.Read(b); err != nil || len(r.Good["r1"]) != 1 {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestSecretsAreNeverNoted(t *testing.T) {
	for text, bad := range map[string]bool{
		"The admin password is hunter22 now": true, "api_key = 12345678abc": true, "it uses sk-ant-abcdefgh123": true, "token: abcdef123456": true,
		"The password file moved to vault two": false, "Passwords are kept in the manager": false, "Each reply has 4096 tokens at most": false,
		"The server's token limit is now 4096": false, "max tokens: 4096": false, "The token budget is 32000 a day": false,
		"The access token is abcdef123456": true, "The token for the limit service is abcdef123456": true, "The token limit password is hunter22": true, "token limit: sk-abcdefgh12345": true,
	} {
		j := Job{Kind: JobFacts, Items: []JobItem{{ID: "r1", Text: text}}}
		b, _ := json.Marshal(FactsAnswer{"r1": {HoldsFact, []FoundFact{{text, text, "what holds", text, "agent", "done"}}}})
		r, _ := j.Read(b)
		if got := strings.Contains(strings.Join(r.Dropped, ";"), "looks like a password"); got != bad || bad && len(r.Good) > 0 {
			t.Errorf("%q: %+v", text, r)
		}
	}
}

func TestTroubleAnswers(t *testing.T) {
	j := Job{Kind: JobTrouble, Items: []JobItem{{ID: "r1", Text: "seen 3 times"}, {ID: "r2", Text: "seen 2 times"}}}
	for in, want := range map[string]string{
		`{"findings":[{"signals":["r1"],"problem":"seen 3 times","fix":"x","level":"gate","enforcer":"the gate"}],"skipped":["r2"]}`: "",
		`{"findings":[{"signals":["r1"],"problem":"seen 7 times","fix":"x","level":"skill"}],"skipped":["r2"]}`:                      `"7" is in the problem`,
		`{"findings":[{"signals":["r1"],"problem":"p","fix":"x","level":"gate"}],"skipped":["r2"]}`:                                  "names what enforces it",
		`{"findings":[{"signals":["r1"],"problem":"p","fix":"x","level":"magic"}],"skipped":["r2"]}`:                                 `level "magic"`,
		`{"findings":[{"signals":[],"problem":"p","fix":"x","level":"skill"}],"skipped":["r1","r2"]}`:                                "names no record",
		`{"findings":[],"skipped":["r1"]}`: "r2 is not accounted for",
	} {
		got := strings.Join(j.Problems([]byte(in)), "; ")
		if (want == "") != (got == "") || !strings.Contains(got, want) {
			t.Errorf("%s: %q, want %q", in, got, want)
		}
	}
}

func TestNobodyCanAskForAJob(t *testing.T) {
	if _, bad := ParseBrief([]byte(`{"goal":"g","brief":"b","job":{"kind":"facts"}}`)); len(bad) == 0 {
		t.Fatal("a brief asked for the harness's own work")
	}
	j := Task{Spec: Spec{Capabilities: []string{"read", "work", "memory"}, Job: &Job{Kind: JobFacts}}}
	for _, x := range Builtins {
		if ToolProblem(j, x.Name) == "" {
			t.Error("a job may use", x.Name)
		}
	}
	if len(ToolsFor(j)) > 0 {
		t.Error("a job is offered tools")
	}
}

func TestAGuessIsNotAFact(t *testing.T) {
	const text = "Look into it: failed. It might be the proxy, or perhaps a clock. The proxy listens on port 3128. Reports come in May as PDF"
	for quote, want := range map[string]bool{"might be the proxy": true, "or perhaps a clock.": true, "be the proxy, or perhaps": true,
		"proxy listens on port 3128": false, "The proxy listens on port 3128.": false, "Reports come in May as PDF": false,
		"a clock. The proxy listens": false} {
		if got := doubt(text, plainText(quote)) != ""; got != want {
			t.Errorf("%q: %v", quote, got)
		}
	}
}

func TestOnlyWhatWasMadeUpIsCutFromANote(t *testing.T) {
	j := Job{Kind: JobSummary, Items: []JobItem{{ID: "step1", Text: "Ran: sed -n 14p /etc/reports/main.conf\nOutput: listen = 80800"}}}
	for note, want := range map[string]string{
		"step1: Line 14 of /etc/reports/main.conf says 80800.":                                       "Line 14 of /etc/reports/main.conf says 80800.",
		"/etc/reports/main.conf says 80800, which is no valid port (1-65535) and looks like a typo.": "/etc/reports/main.conf says 80800, which is no valid port and looks like a typo.",
		"/etc/reports/main.conf says 80800. Port 443 is free. The file has to change.":               "/etc/reports/main.conf says 80800. The file has to change.",
		"Line 14 of /etc/reports/main.conf says 8080.":                                               "",
		"Line 14 says 9090.":            "",
		"It is in /etc/other/main.conf": "",
	} {
		good, dropped := j.Notes(SummaryAnswer{Notes: []string{note}})
		if got := strings.Join(good, "|"); got != want || (dropped == 1) != (want == "") {
			t.Errorf("%q became %q, %d dropped", note, got, dropped)
		}
	}
}

func TestAddingUpIsNotMakingUp(t *testing.T) {
	j := Job{Kind: JobTrouble, Items: []JobItem{{ID: "r1", Text: "Seen 4 times in 3 tasks."}, {ID: "r2", Text: "Seen 3 times in 2 tasks."}}}
	for says, ok := range map[string]bool{"It failed 7 times in 5 tasks.": true, "It failed 4 times.": true, "It failed 9 times.": false} {
		b, _ := json.Marshal(TroubleAnswer{Findings: []FoundTrouble{{Signals: []string{"r1", "r2"}, Problem: says, Fix: "Check it first", Level: "skill"}}})
		bad := strings.Join(j.Problems(b), "; ")
		if strings.Contains(bad, "none of its records") == ok {
			t.Errorf("%q: %q", says, bad)
		}
	}
}
