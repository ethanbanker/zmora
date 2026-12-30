package model

import (
	"encoding/json"

	"zmora/internal/core"
)

// Composition is what one model call's body is made of, in characters.
// Dec 30 gap audit: standing prose was capped by test (~4.6k tokens) yet
// trivial tasks burned 23–29k tokens, because the per-call injectors —
// native tool schemas duplicating the prose, skills catalogue, persona,
// memory reminder, history — had no ceiling and no name. This names
// them; platform reports the last first call per tier, and
// prompt_size_test.go ceilings the whole body per shape.
type Composition struct {
	Tier         string `json:"tier"`
	ViaCLI       bool   `json:"via_cli,omitempty"` // no native tool list; prose carries the tools
	SystemChars  int    `json:"system_chars"`      // standing prose, catalogue/persona/skills included
	NativeTools  int    `json:"native_tools_chars"`
	Catalogue    int    `json:"catalogue_chars"`
	Persona      int    `json:"persona_chars"`
	Skills       int    `json:"skills_chars"`
	Memory       int    `json:"memory_chars"` // reminder in the opening
	OpeningChars int    `json:"opening_chars"`
	HistoryChars int    `json:"history_chars"` // steps as shown, after dedup/clipping
	TotalChars   int    `json:"total_chars"`
	EstTokens    int    `json:"est_tokens"` // chars/4, the rough count the ceilings use
}

// PromptComposition measures the body a call for t would send. viaCLI is
// the Claude Code path (prose only, no native tools); otherwise the
// native tool list is counted as it is marshalled.
func PromptComposition(t core.Task, viaCLI bool) Composition {
	c := Composition{Tier: t.Tier, ViaCLI: viaCLI}
	c.SystemChars = len(system(t, viaCLI))
	if !viaCLI && t.Spec.Job == nil {
		for _, f := range toolList(t) {
			b, _ := json.Marshal(map[string]any{"name": f.name, "description": f.desc, "parameters": f.input})
			c.NativeTools += len(b)
		}
	}
	if !trivialHelper(t) {
		c.Catalogue = len(t.Given.Catalogue)
	}
	c.Persona, c.Skills = len(t.Given.Persona), len(t.Given.Skills)
	c.Memory = len(core.Reminder(t))
	c.OpeningChars = len(opening(t))
	steps, dropped := recent(t)
	hist := len(before(t, dropped))
	for _, s := range deduped(steps) {
		hist += len(asText(s))
	}
	c.HistoryChars = hist
	c.TotalChars = c.SystemChars + c.NativeTools + c.OpeningChars + c.HistoryChars
	c.EstTokens = c.TotalChars / 4
	return c
}

// FirstCall reports whether this call is the task's first model call in
// its current attempt, which is the one composition is recorded for.
func FirstCall(t core.Task) bool {
	for _, s := range t.Steps[min(t.AttemptStart, len(t.Steps)):] {
		if s.Response != nil {
			return false
		}
	}
	return true
}
