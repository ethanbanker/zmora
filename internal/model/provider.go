package model

import (
	"context"
	"fmt"
	"time"

	"zmora/internal/core"
)

// Models is what the daemon needs from this package.
type Models interface {
	// Choose says what a call for this task and tier would use, before it is made.
	Choose(t core.Task, tier string, spent Spent) (Choice, error)
	Call(ctx context.Context, t core.Task, req core.ModelRequested) (Reply, error)
	// Embed turns texts into numbers, for the embedding role.
	Embed(ctx context.Context, profile string, req core.ModelRequested, texts []string) ([][]float32, core.Usage, error)
	Slots(provider string) int
	// ModelCap is one model's own admission cap, where set (model_slots).
	ModelCap(provider, model string) (int, bool)
	// ChooseSpill is Choose plus capability-split dispatch for a queued
	// task: small-first to a smaller sibling, gated spill when the
	// first model is full; see Router. The string is a dispatch note.
	ChooseSpill(t core.Task, tier string, spent Spent, queued bool, full func(provider, model string) bool) (Choice, string, error)
	// PickModel plans the chain step naming this provider/model (seat affinity).
	PickModel(t core.Task, tier, provider, model string, spent Spent) (Choice, bool)
	// ViaCLI: calls go through Claude Code, which has no native tools.
	ViaCLI(provider string) bool
	// BudgetFallthrough: the free tier a budget-blocked task falls
	// through to when its own tier cannot run within the budget, and why.
	BudgetFallthrough(t core.Task, tier string, spent Spent) (string, string)
	Rest(provider string, until time.Time, why string)
	// RestModel rests one model of a provider, not the whole provider.
	RestModel(provider, model string, until time.Time, why string)
	CheckAll(ctx context.Context) []Status
	Poll(ctx context.Context) []Mode
	Statuses() []Status
}

type Reply struct {
	Action core.Action
	// Usage is what the call used, as the provider reported it; where it
	// reported nothing, TokensOut is counted from what arrived. It is filled
	// in on failure too when anything was generated, so budgets that look at
	// the recorded usage see the call. See readStream.
	Usage core.Usage
	Model string // what actually answered
	// Rest: the answer is good, but do not use it again yet. With no Model
	// that is the whole provider; with one, only that model.
	Rest   *Problem
	window int // what the model can take in, if the answer says so
}

// Problem means a provider, or one model of it, cannot be used until Until. It
// is not the task's fault, and the next step of the chain may take over.
//
// Model empty rests the whole provider: the sign-in, the account or the
// machine is the problem, so no model there would work. Model set rests only
// that model: one server can serve several models, and one of them being
// missing, overloaded or broken says nothing about its siblings, which stay
// in the chain. Events recorded before Model existed have none and rest the
// provider, as they did when written.
type Problem struct {
	Provider string    `json:"provider"`
	Model    string    `json:"model,omitempty"`
	Until    time.Time `json:"until"`
	Why      string    `json:"why"`
	// LoggedOut: no wait helps; a person has to sign in or enter a new key.
	// Always the whole provider: the key or sign-in is what was refused.
	LoggedOut bool `json:"-"`
}

func (p *Problem) Error() string {
	if p.LoggedOut {
		return fmt.Sprintf("%s: %s", p.Provider, p.Why)
	}
	return fmt.Sprintf("%s: %s (until %s)", p.Provider, p.Why, clock(p.Until))
}

// cacheWrite and cacheRead are what caching part of a prompt costs relative to
// sending it, by Anthropic's price list. The newest models read for less than this,
// so a budget that counts with it is never passed.
const cacheWrite, cacheRead = 1.25, 0.1

func cost(u core.Usage, p core.Plan) float64 {
	plain := float64(u.TokensIn - u.CacheRead - u.CacheWrite)
	in := plain + float64(u.CacheRead)*cacheRead + float64(u.CacheWrite)*cacheWrite
	return (in*p.PriceIn + float64(u.TokensOut)*p.PriceOut) / 1e6
}
