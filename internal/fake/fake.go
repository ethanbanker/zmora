// Package fake is a scripted model. The script travels in the task brief, so a
// restarted daemon gives the same answers.
package fake

import (
	"context"
	"encoding/json"
	"errors"
	"hash/fnv"
	"strings"
	"time"

	"zmora/internal/core"
	"zmora/internal/model"
)

type Turn struct {
	SleepMS int         `json:"sleep_ms,omitempty"`
	Error   string      `json:"error,omitempty"`
	Tokens  int         `json:"tokens,omitempty"`
	Action  core.Action `json:"action"`
}

// Script answers step N with Turns[N-1]; the last turn repeats. A tier listed
// in Tiers has its own turns, counted from the start of the attempt.
type Script struct {
	Turns []Turn            `json:"turns,omitempty"`
	Tiers map[string][]Turn `json:"tiers,omitempty"`
	Tries map[int][]Turn    `json:"tries,omitempty"` // for one of several attempts at a brief
}

type Model struct{}

// Choose keeps an answer within the task's tokens, as the router does.
func (Model) Choose(t core.Task, tier string, _ model.Spent) (model.Choice, error) {
	plan := core.Plan{Provider: "fake", Billing: "fake"}
	if why := model.TokensLeft(t, tier, &plan); why != "" {
		return model.Choice{}, &model.Unavailable{Why: why, OverTask: true}
	}
	return model.Choice{Provider: "fake", Model: "fake-" + tier, Plan: plan}, nil
}

// Embed: texts that share words are alike.
func (Model) Embed(_ context.Context, _ string, _ core.ModelRequested, texts []string) (out [][]float32, u core.Usage, err error) {
	for _, t := range texts {
		v := make([]float32, 256)
		for _, w := range strings.Fields(strings.ToLower(t)) {
			h := fnv.New32a()
			h.Write([]byte(w))
			v[h.Sum32()%256]++
		}
		out = append(out, append(v, 1))
	}
	return out, core.Usage{TokensIn: len(texts)}, nil
}
func (Model) Slots(string) int                    { return 64 }
func (Model) ModelCap(string, string) (int, bool) { return 0, false }
func (m Model) ChooseSpill(t core.Task, tier string, spent model.Spent, _ bool, _ func(string, string) bool) (model.Choice, string, error) {
	c, err := m.Choose(t, tier, spent)
	return c, "", err
}
func (Model) PickModel(core.Task, string, string, string, model.Spent) (model.Choice, bool) {
	return model.Choice{}, false
}
func (Model) ViaCLI(string) bool { return false }
func (Model) BudgetFallthrough(core.Task, string, model.Spent) (string, string) {
	return "", ""
}
func (Model) Rest(string, time.Time, string)              {}
func (Model) RestModel(string, string, time.Time, string) {}
func (Model) CheckAll(context.Context) []model.Status     { return nil }
func (Model) Poll(context.Context) []model.Mode           { return nil }
func (Model) Statuses() []model.Status                    { return nil }

func (Model) Call(ctx context.Context, t core.Task, req core.ModelRequested) (model.Reply, error) {
	if t.Spec.Job != nil {
		return model.Reply{Action: job(*t.Spec.Job), Model: req.Model, Usage: core.Usage{TokensIn: 10, TokensOut: 5, CostUSD: 0.001}}, nil
	}
	var s Script
	if err := json.NewDecoder(strings.NewReader(t.Spec.Brief)).Decode(&s); err != nil {
		return model.Reply{}, errors.New("fake model: the brief is not a script")
	}
	turns, n := s.Turns, len(t.Steps)
	if own := s.Tiers[req.Tier]; own != nil {
		turns, n = own, n-t.AttemptStart
	}
	if own := s.Tries[t.Spec.Try]; own != nil {
		turns = own
	}
	if len(turns) == 0 {
		return model.Reply{}, errors.New("fake model: no turns for tier " + req.Tier)
	}
	turn := turns[min(n, len(turns))-1]
	select {
	case <-time.After(time.Duration(turn.SleepMS) * time.Millisecond):
	case <-ctx.Done():
		return model.Reply{}, ctx.Err()
	}
	if turn.Error != "" {
		return model.Reply{}, errors.New(turn.Error)
	}
	out := max(turn.Tokens, 5)
	if req.MaxTokens > 0 { // no model writes more than it was given room for
		out = min(out, req.MaxTokens)
	}
	return model.Reply{Action: turn.Action, Model: req.Model, Usage: core.Usage{TokensIn: 10, TokensOut: out, CostUSD: 0.001}}, nil
}
