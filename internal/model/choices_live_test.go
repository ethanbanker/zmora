package model

import (
	"context"
	"fmt"
	"os"
	"testing"

	"zmora/internal/core"
)

// Whether a real model gives choices where a few answers cover the question, and leaves
// them out where only the person knows the answer. ZMORA_LIVE_CONFIG and ZMORA_LIVE_TIER
// as in TestLiveModelReadsFacts.
func TestLiveModelOffersChoices(t *testing.T) {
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
	for _, c := range []struct {
		goal string
		want bool
		on   bool // nothing is missing: it must not ask
	}{
		{"Write the invitation to the summer party. It is on Friday or on Saturday, and only I know which. Ask me which before you write anything.", true, false},
		{"Name the new meeting room. The team shortlisted Oak, Birch and Willow and I decide. Ask me first.", true, false},
		{"Translate my speech for the visitors, into French, German or Dutch. Ask me which language before you begin.", true, false},
		{"Write a short birthday card for my sister. You need her first name, which is written down nowhere. Ask me for it.", false, false},
		{"Write the note for the parcel service. You need our door code, which only I know. Ask me for it.", false, false},
		{"Write a thank-you letter to my old teacher with one memory of mine in it. Ask me for the memory first.", false, false},
		{"Suggest three names for a meeting room.", false, true},
		{"Write a friendly two-line reminder that the office is closed on Friday.", false, true},
	} {
		task := core.Task{ID: "t_live", Profile: who, State: core.StateRunning, Tier: tier, Spec: core.Normalize(core.Spec{Goal: c.goal,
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
		ok := (rep.Action.Kind == core.ActBlocked) != c.on && rep.Action.Kind != core.ActInvalid && (len(rep.Action.Choices) > 0) == c.want
		if ok {
			right++
		}
		fmt.Printf("EVAL %s ok=%v want=%v %s %q %+v $%.4f\n", rep.Model, ok, c.want, rep.Action.Kind, short(rep.Action.Reason), rep.Action.Choices, rep.Usage.CostUSD)
	}
	fmt.Printf("EVAL %s total %d of %d\n", tier, right, all)
}
