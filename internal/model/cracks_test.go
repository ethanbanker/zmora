package model

import (
	"testing"

	"zmora/internal/core"
)

// History is capped by the serving model's context, not the smallest
// context anywhere in the chain: a small fallback must not shorten
// every long task, and an unknown serving context leaves the person's
// setting standing.
func TestHistoryCappedByServingModelOnly(t *testing.T) {
	mk := func(steps ...Step) Config {
		return Config{Chains: map[string]map[string]Chain{
			"ada": {core.TierOrchestrator: {Steps: steps}}}}
	}
	big, small, unknown := Step{Context: 262144}, Step{Context: 8192}, Step{}
	if got := mk(big, small).History("ada", core.TierOrchestrator); got != DefaultHistoryKB*1000 {
		t.Errorf("big serving, small fallback: history %d, want %d", got, DefaultHistoryKB*1000)
	}
	if got := mk(unknown, small).History("ada", core.TierOrchestrator); got != DefaultHistoryKB*1000 {
		t.Errorf("unknown serving, small fallback: history %d, want %d", got, DefaultHistoryKB*1000)
	}
	if got := mk(small, big).History("ada", core.TierOrchestrator); got >= DefaultHistoryKB*1000 {
		t.Errorf("small serving: history %d, want capped below %d", got, DefaultHistoryKB*1000)
	}
}
