package model

import (
	"errors"
	"strings"
	"testing"

	"zmora/internal/core"
)

// One answer cannot take a task past its token budget. With less left than an
// answer needs, the call is not made, and that counts as the task's budget.
func TestOneAnswerStaysWithinTheTasksTokens(t *testing.T) {
	r := open(t, config())
	task := core.Task{Profile: "ada", Spec: core.Spec{Budget: core.Budget{MaxTokens: 10000}}, Usage: core.Usage{TokensOut: 4000}}
	c, err := r.Choose(task, core.TierHelpers, nil)
	if err != nil || c.Plan.MaxTokens != 6000 {
		t.Fatalf("%v: room for %d tokens, 6000 are left", err, c.Plan.MaxTokens)
	}
	task.Usage.TokensOut = 1000
	if c, _ := r.Choose(task, core.TierHelpers, nil); c.Plan.MaxTokens != DefaultTokens {
		t.Fatalf("room for %d tokens, the step allows %d", c.Plan.MaxTokens, DefaultTokens)
	}
	task.Usage.TokensOut = 7000
	_, err = r.Choose(task, core.TierHelpers, nil)
	var no *Unavailable
	if !errors.As(err, &no) || !no.OverTask || !strings.Contains(no.Why, "3000 are left") {
		t.Fatalf("called with 3000 tokens left: %v", err)
	}
}
