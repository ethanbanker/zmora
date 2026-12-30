package core

import "strings"

// Model display names. The routing id of a model is what chains, locks
// and the record use; what a person reads on a timeline, the platform
// readout or a helper's result may say more. A chain step may carry a
// display_name (model.Step) for that; without one, a known local build
// gets its label here so the surface is honest about what ran without
// anybody editing config first. The id itself never changes.

// knownModelLabels are display labels for model ids whose bare name
// hides what the build is. qwen4-caldera is an abliterated
// ("heretic") Qwen build — refusal behaviour largely removed — and
// every surface that names it should say so, because how much to
// trust its output turns on it (docs/LOCAL-MODEL-GUARDRAILS.md). A
// display_name on the chain step overrides the label.
var knownModelLabels = map[string]string{
	"qwen4-caldera": "qwen4-caldera (heretic)",
}

// ModelDisplayName is a model id as people read it, with no config in
// hand: the known label, or the id itself.
func ModelDisplayName(model string) string {
	if label := knownModelLabels[strings.ToLower(strings.TrimSpace(model))]; label != "" {
		return label
	}
	return model
}
