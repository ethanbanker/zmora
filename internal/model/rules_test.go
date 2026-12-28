package model

import (
	"slices"
	"testing"

	"zmora/internal/core"
)

// A web address a task made up asks unless the owner said otherwise, and a
// person's own rules can only ask more.
func TestMadeUpAddressesAskUnlessTheOwnerSaysNo(t *testing.T) {
	c := config()
	if !slices.Contains(c.RulesFor("").Ask(), core.AskMadeUp) || !slices.Contains(c.RulesFor("ben").Ask(), core.AskMadeUp) {
		t.Fatal("it does not ask by default")
	}
	c.People[1].Rules = &Rules{Approvals: map[string]string{core.AskMadeUp: "auto"}}
	if !slices.Contains(c.RulesFor("ben").Ask(), core.AskMadeUp) {
		t.Fatal("a person's own rules made it ask less")
	}
	c.Approvals = map[string]string{core.AskMadeUp: "auto"}
	if slices.Contains(c.RulesFor("").Ask(), core.AskMadeUp) || slices.Contains(c.RulesFor("ben").Ask(), core.AskMadeUp) {
		t.Fatal("the owner's choice does not hold")
	}
	c.People[1].Rules = &Rules{Approvals: map[string]string{core.AskMadeUp: "ask"}}
	if !slices.Contains(c.RulesFor("ben").Ask(), core.AskMadeUp) {
		t.Fatal("a person cannot ask more")
	}
	c.Approvals = map[string]string{core.AskMadeUp: "maybe"}
	if c.check() == nil {
		t.Fatal("a value that is neither ask nor auto was accepted")
	}
}

// A person's own rules can only be stricter than the common ones. A looser value,
// such as one an older version stored, counts as the common one at once.
func TestOwnRulesAreOnlyStricter(t *testing.T) {
	c := config()
	c.TaskBudget = core.Budget{MaxTokens: 9000, MaxCostUSD: 0.25} // minutes: the default
	c.ApprovalWaitS, c.HandOver = 600, core.HandOver{Steps: 10}
	loose := Rules{TaskBudget: core.Budget{MaxTokens: 50_000, MaxWallSeconds: 7 * 24 * 3600, MaxCostUSD: 900},
		ApprovalWaitS: MostWaitS, BoardApprovalWaitS: MostWaitS, HandOver: core.HandOver{Steps: core.MaxSteps, Tokens: MostSmallTokens}}
	c.People[1].Rules = &loose
	if got, want := c.RulesFor("ben"), c.RulesFor(""); got.TaskBudget != want.TaskBudget || got.ApprovalWaitS != want.ApprovalWaitS ||
		got.BoardApprovalWaitS != want.BoardApprovalWaitS || got.HandOver != want.HandOver {
		t.Errorf("looser own rules were used: %+v, everyone has %+v", got, want)
	}
	tight := Rules{TaskBudget: core.Budget{MaxTokens: 5000, MaxWallSeconds: 120, MaxCostUSD: 0.1},
		ApprovalWaitS: 300, BoardApprovalWaitS: 3600, HandOver: core.HandOver{Steps: 5, Tokens: 1000}}
	c.People[1].Rules = &tight
	if got := c.RulesFor("ben"); got.TaskBudget != tight.TaskBudget || got.ApprovalWaitS != 300 || got.BoardApprovalWaitS != 3600 || got.HandOver != tight.HandOver {
		t.Errorf("stricter own rules were not used: %+v", got)
	}
}
