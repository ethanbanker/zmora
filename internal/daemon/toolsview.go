package daemon

import (
	"cmp"
	"strings"

	"zmora/internal/core"
)

// ToolRule is one tool of the hand, as the Rules page shows it.
type ToolRule struct {
	Name, Risk, From, About string
	Asks                    bool // always needs a yes
}

var riskWords = map[string]string{
	core.ClassRead:          "Only looks at things",
	core.ClassWork:          "Changes files in the task's own folders",
	core.ClassExternalRead:  "Reads from outside this machine, such as web pages",
	core.ClassExternalWrite: "Sends something out or changes something elsewhere",
	core.ClassDestructive:   "Can delete or destroy things",
	core.ClassSpend:         "Can spend money",
}

// toolRules lists the built-in tools and the hand's own, in that order.
func toolRules(own []core.Tool) []ToolRule {
	var out []ToolRule
	for _, t := range append(append([]core.Tool(nil), core.Builtins...), own...) {
		from := "Built in"
		if t.Command != nil || t.From != "" {
			from = cmp.Or(t.From, "tools file")
		}
		out = append(out, ToolRule{Name: t.Name, Risk: cmp.Or(riskWords[t.Class], "Unknown, so it always asks"), From: from,
			About: strings.TrimSpace(t.Description), Asks: core.NeedsApproval(core.Task{}, t.Class)})
	}
	return out
}
