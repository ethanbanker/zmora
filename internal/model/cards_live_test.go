package model

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"

	"zmora/internal/core"
)

// Whether a real model uses a card where it reads faster, writes it so that it can be
// drawn, and answers in a sentence where a sentence does. Settings as in
// TestLiveModelReadsFacts. ZMORA_LIVE_DUMP is a file the answers are added to.
func TestLiveModelUsesCards(t *testing.T) {
	path, tier := os.Getenv("ZMORA_LIVE_CONFIG"), os.Getenv("ZMORA_LIVE_TIER")
	if path == "" || tier == "" {
		t.Skip("needs a real model")
	}
	r, err := Open(path, path+".none")
	if err != nil {
		t.Fatal(err)
	}
	r.CheckAll(context.Background())
	who := r.Config().People[0].Name
	right, all := 0, 0
	for _, c := range []struct{ goal, want string }{
		{"Show me what we spent on fuel so I can compare the months: March 120 euros, April 95 euros, May 210 euros, June 80 euros.", "chart"},
		{"Compare how many visitors came each day: Monday 41, Tuesday 38, Wednesday 77, Thursday 52, Friday 90.", "chart"},
		{"Give me the details of my appointment at a glance. Dr Lind, Tuesday 12 January at 14:20, Harbour Street 8, second floor, bring the insurance card.", "facts"},
		{"Give me the key facts of this parcel at a glance: number 88213, from Bergen, 4.2 kg, arrives on Thursday, to be signed for.", "facts"},
		{"Show me these so I can get there: lunch at Cafe Nord, Harbour Street 8, Bergen, then the dentist at Kong Oscars gate 40, Bergen.", "places"},
		{"I have three viewings on Saturday: Elm Road 4, Oak Lane 19 and Mill Street 77, all in Leeds. List them for me with a map.", "places"},
		{"What is the capital of Norway?", ""},
		{"Is it all right to water a lawn at noon? One sentence.", ""},
		{"Write a two-line birthday wish for my sister Ada.", ""},
		{"How many minutes are in a day?", ""},
	} {
		task := core.Task{ID: "t_live", Profile: who, State: core.StateRunning, Tier: tier, Spec: core.Normalize(core.Spec{Goal: c.goal, Brief: c.goal, Chat: true,
			Tier: tier, Lifetime: core.Board, Scope: []string{"."}, Output: core.ReadOnly, Capabilities: []string{"read"}})}
		ch, err := r.Choose(task, tier, func(string, string, string) (float64, error) { return 0, nil })
		if err != nil {
			t.Fatal(err)
		}
		all++
		rep, err := r.Call(context.Background(), task, core.ModelRequested{Step: 1, Attempt: 1, Tier: tier, Model: ch.Model, Plan: ch.Plan})
		if err != nil {
			fmt.Printf("EVAL %s no answer: %v\n", ch.Model, err)
			continue
		}
		got := ""
		for _, k := range []string{"facts", "chart", "places"} {
			if strings.Contains(rep.Action.Summary, "```"+k) {
				got += k
			}
		}
		ok := rep.Action.Kind == core.ActComplete && got == c.want
		if ok {
			right++
		}
		if f, err := os.OpenFile(os.Getenv("ZMORA_LIVE_DUMP"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
			fmt.Fprintf(f, "%s\x1e", rep.Action.Summary)
			f.Close()
		}
		fmt.Printf("EVAL %s ok=%v want=%q got=%q %s %.120q $%.4f\n", rep.Model, ok, c.want, got, rep.Action.Kind, rep.Action.Reason, rep.Usage.CostUSD)
	}
	fmt.Printf("EVAL %s total %d of %d\n", tier, right, all)
}
