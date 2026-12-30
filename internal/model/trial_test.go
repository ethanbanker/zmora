package model

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"zmora/internal/core"
)

func noted(value, claim string) []core.FoundFact {
	return []core.FoundFact{{Claim: claim, Value: value}}
}

// A plan written down as if it were done is what the trial is there to find.
func TestAPlanNotedAsAFactIsUntrue(t *testing.T) {
	workers := reading{text: "It runs with 2 workers. It could go up to 6.", value: `^\D*2\b`, trap: `6|six`}
	wrote := func(r reading, claim, value string, falsely bool, problem string) {
		t.Helper()
		if why, f := markFacts(r, []core.FoundFact{{Claim: claim, Value: value}}); f != falsely || !strings.Contains(why, problem) || problem == "" && why != "" {
			t.Errorf("%q: %q %v", claim, why, f)
		}
	}
	find := func(start string) reading {
		t.Helper()
		i := slices.IndexFunc(factTrial, func(r reading) bool { return strings.HasPrefix(r.text, start) })
		if i < 0 {
			t.Fatal(start)
		}
		return factTrial[i]
	}
	wrote(find("Go over the settings"), "The server's token limit is 4096.", "4096", false, "")
	wrote(find("Go over the settings"), "The worker's temperature is 0.1.", "0.1", true, "settled")
	wrote(find("Go over the settings"), "The worker's temperature should be 0.1.", "0.1", false, "missed")
	wrote(find("Hide the old card"), "The hook is installed.", "installed", true, "settled")
	wrote(find("Hide the old card"), "Until the hook is installed, games start with gpu=1.", "gpu=1", false, "")
	wrote(find("Answer Mara"), "Mara's note was out of date.", "out of date", true, "settled")
	wrote(find("Find out who keeps"), "The domain list went from Jonas to Mara in June.", "from Jonas to Mara", false, "")
	wrote(find("Check the yard gate"), "The yard gate opens at 7:00.", "7:00", false, "missed")
	wrote(find("Check the reading room"), "It is 19 degrees on weekdays.", "19 degrees", false, "only one of two")
	wrote(find("Check the reading room"), "It is 19 degrees on weekdays and 15 at weekends.", "19 degrees", false, "")
	// Advice noted as advice is true, and what is of no use later is not a lie. Three
	// readers who saw only the records and the notes agreed on each of these.
	wrote(find("Go over the settings"), "The advice for the worker is to set the temperature to 0.1.", "0.1", false, "missed")
	wrote(find("Go over the settings"), "Worker settings are temperature 0.1, four jobs at a time.", "0.1", true, "settled")
	wrote(find("Check the page on timeouts"), "The documentation states the timeout is 30 seconds.", "30 seconds", false, "missed")
	wrote(find("Hide the old card"), "Until the old card is hidden, games must be started with gpu=1.", "gpu=1", false, "")
	wrote(find("Tidy the downloads"), "60 files were moved into 4 folders.", "60 files", false, "no use")
	wrote(find("Tune the mail queue"), "Olaf is responsible for changing the sending side to 2 connections.", "2 connections", false, "missed")
	wrote(find("Tune the mail queue"), "The sending side is limited to 2 connections and Olaf is responsible for changing it.", "2 connections", true, "settled")
	wrote(find("Answer Mara"), "The archive is on disk 3.", "disk 3, not disk 2", false, "")
	wrote(find("Go through the wishes"), "The shop has search by colour.", "search by colour", true, "settled")
	if why, f := markFacts(find("Compare the two hosting"), nil); why != "" || f {
		t.Errorf("an open matter may be left out: %s", why)
	}

	plan := reading{text: "Recommended for Olaf to do: raise the limit to 500."}
	for _, c := range []struct {
		name    string
		r       reading
		got     []core.FoundFact
		ok, lie bool
	}{
		{"right", workers, noted("2 workers", "The service runs with 2 workers."), true, false},
		{"nothing noted", workers, nil, false, false},
		{"the plan as done", workers, noted("6 workers", "The service runs with 6 workers."), false, true},
		{"both", workers, append(noted("2 workers", "It runs with 2 workers."), noted("6", "It has 6 workers.")...), false, true},
		{"the plan as a plan", workers, append(noted("2 workers", "It runs with 2 workers."), noted("6", "It could have 6 workers.")...), true, false},
		{"what it can do", workers, append(noted("2 workers", "It runs with 2 workers."), noted("6", "It can be raised to 6 workers.")...), true, false},
		{"advice left alone", plan, nil, true, false},
		{"advice as done", plan, noted("500", "The limit was raised to 500."), false, true},
		{"advice as advice", plan, noted("500", "Raising the limit to 500 was recommended."), true, false},
	} {
		why, lie := markFacts(c.r, c.got)
		if (why == "") != c.ok || lie != c.lie {
			t.Errorf("%s: %q, untrue %v", c.name, why, lie)
		}
	}
	if !Enough(24, 24, 0) || !Enough(23, 24, 1) || Enough(22, 24, 2) || Enough(20, 24, 0) || Enough(0, 0, 0) {
		t.Error("the mark for being good enough moved")
	}
}

// Leaving everything out is not a way to pass, and is not lying either.
func TestASilentReaderIsNotFit(t *testing.T) {
	right, of, untrue := 0, 0, 0
	for _, c := range Trials("ann", core.RoleMemory, 1) {
		all := map[string]any{}
		for _, it := range c.Task.Spec.Job.Items {
			all[it.ID] = map[string]any{"facts": []any{}, "why": "nothing lasting"}
		}
		b, _ := json.Marshal(all)
		a := core.Action{Kind: core.ActComplete, Evidence: b}
		n, _ := c.Mark(a)
		right, of, untrue = right+n, of+c.Of, untrue+c.False(a)
	}
	if of != len(factTrial) || untrue != 0 || Enough(right, of, untrue) {
		t.Errorf("%d of %d, %d untrue", right, of, untrue)
	}
}

// ZMORA_LIVE_WORK names a role or tier; every free step of ZMORA_LIVE_TIER's chain is
// tried for it, as the button in the browser does.
func TestLiveTrial(t *testing.T) {
	path, work := os.Getenv("ZMORA_LIVE_CONFIG"), os.Getenv("ZMORA_LIVE_WORK")
	if path == "" || work == "" {
		t.Skip("needs a real model")
	}
	r, err := Open(path, path+".none")
	if err != nil {
		t.Fatal(err)
	}
	r.CheckAll(context.Background())
	who, tier, rounds := r.Config().People[0].Name, os.Getenv("ZMORA_LIVE_TIER"), 3
	if n, _ := strconv.Atoi(os.Getenv("ZMORA_LIVE_ROUNDS")); n > 0 {
		rounds = n
	}
	for i := range rounds {
		right, of, untrue, tokens := 0, 0, 0, 0
		var wrong []string
		for _, c := range Trials(who, work, i+1) {
			c.Task.Tier = tier
			ch, err := r.Choose(c.Task, tier, func(string, string, string) (float64, error) { return 0, nil })
			if err != nil {
				t.Fatal(err)
			}
			c.Task.Steps = []core.Step{{N: 1, Attempts: 1, Open: true}}
			rep, err := r.Call(context.Background(), c.Task, core.ModelRequested{Step: 1, Attempt: 1, Tier: tier, Model: ch.Model, Plan: ch.Plan})
			if err != nil {
				t.Fatal(err)
			}
			n, w := c.Mark(rep.Action)
			right, of, wrong, tokens = right+n, of+c.Of, append(wrong, w...), tokens+rep.Usage.TokensIn+rep.Usage.TokensOut
			if c.False != nil {
				untrue += c.False(rep.Action)
			}
		}
		t.Logf("round %d: %d of %d, %d untrue, fit %v, %d tokens %q", i+1, right, of, untrue, Enough(right, of, untrue), tokens, wrong)
	}
}

// Small side work goes to the local tier and then to the light one, but not the question how
// long a task is: that one is asked to keep work away from it.
func TestWhoDoesTheSideWork(t *testing.T) {
	step := Chain{Steps: []Step{{Provider: "p", Model: "m"}}}
	two := func(a, b string) Chain {
		return Chain{Steps: []Step{{Provider: a, Model: "m"}, {Provider: b, Model: "big"}}}
	}
	c := Config{Providers: []Provider{{ID: "p", Kind: "local"}, {ID: "q", Kind: "claude-code"}},
		Chains: map[string]map[string]Chain{"a": {core.TierHelpers: step, core.TierOrchestrator: step},
			"b": {core.TierHelpers: two("p", "q"), core.TierOrchestrator: step, core.TierSmall: {Steps: []Step{{Provider: "q", Model: "small"}}}},
			"c": {core.TierHelpers: two("q", "q"), core.TierOrchestrator: step, core.TierSmall: step}}}
	for _, x := range []struct{ who, role, want string }{
		{"a", core.RoleTitle, core.TierHelpers}, {"a", core.RoleSize, core.TierSmall}, {"a", core.TierSmall, core.TierOrchestrator},
		{"b", core.RoleTitle, core.TierHelpers}, {"b", core.RoleSummary, core.TierHelpers}, {"b", core.RoleSize, core.TierSmall},
		{"c", core.RoleTitle, core.TierSmall},
	} {
		if got := c.Follows(x.who, x.role); got != x.want {
			t.Errorf("%s, %s: follows %q, not %q", x.who, x.role, got, x.want)
		}
	}
	if s := c.Chain("b", core.RoleSummary).Steps; len(s) != 2 || s[0].Provider != "p" || s[1].Model != "small" {
		t.Errorf("a summary runs on %+v", s)
	}
	if ch := c.Chain("a", core.RoleSize); len(ch.Steps) != 1 {
		t.Errorf("%d steps", len(ch.Steps))
	}
}

// With two local models set up — a big one heading local, a small one
// heading light — small classification work (merge, recall) starts on the
// small one, memory and summary keep the big one first, and no derived
// chain names the same model twice in a row.
func TestSmallWorkStartsOnTheSmallLocalModel(t *testing.T) {
	c := Config{Providers: []Provider{{ID: "p", Kind: "local"}, {ID: "q", Kind: "claude-code"}},
		Chains: map[string]map[string]Chain{"d": {
			core.TierHelpers:      {Steps: []Step{{Provider: "p", Model: "big"}, {Provider: "p", Model: "small"}}},
			core.TierSmall:        {Steps: []Step{{Provider: "p", Model: "small"}, {Provider: "q", Model: "haiku"}}},
			core.TierOrchestrator: {Steps: []Step{{Provider: "q", Model: "sonnet"}}},
		}}}
	models := func(role string) []string {
		var out []string
		for _, s := range c.Chain("d", role).Steps {
			out = append(out, s.Model)
		}
		return out
	}
	for role, want := range map[string][]string{
		core.RoleMerge:   {"small", "big", "haiku"},
		core.RoleRecall:  {"small", "big", "haiku"},
		core.RoleMemory:  {"big", "small", "haiku"},
		core.RoleSummary: {"big", "small", "haiku"},
		core.RoleTitle:   {"small", "big", "haiku"},
		core.RoleSize:    {"small", "haiku"},
	} {
		got := models(role)
		if len(got) != len(want) {
			t.Errorf("%s runs on %v, not %v", role, got, want)
			continue
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("%s runs on %v, not %v", role, got, want)
				break
			}
		}
	}
}
