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
	Rest(provider string, until time.Time, why string)
	CheckAll(ctx context.Context) []Status
	Poll(ctx context.Context) []Mode
	Statuses() []Status
}

type Reply struct {
	Action core.Action
	Usage  core.Usage
	Model  string   // what actually answered
	Rest   *Problem // the answer is good, but do not use this provider again yet
	window int      // what the model can take in, if the answer says so
}

// Problem means the provider cannot be used until Until. It is not the task's
// fault, and the next step of the chain may take over.
type Problem struct {
	Provider string    `json:"provider"`
	Until    time.Time `json:"until"`
	Why      string    `json:"why"`
	// LoggedOut: no wait helps; a person has to sign in or enter a new key.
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
