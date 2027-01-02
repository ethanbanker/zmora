package daemon

import (
	"encoding/json"
	"strings"
	"testing"

	"zmora/internal/core"
)

// Jan 1 2027: a substantial brief a blind worker would guess at is
// refused at delegate time with the missing pieces named; the same
// work briefed whole is admitted. Trivial slices are untouched.
func TestDelegateRefusesThinSubstantialBrief(t *testing.T) {
	e, _ := fullEngine(t)
	parent := core.Task{ID: "t_parent", Profile: "ada", Tier: core.TierOrchestrator,
		Spec: core.Spec{Chat: true, Goal: "show me pictures of dogs", Brief: "show me pictures of dogs",
			Scope: []string{"."}, Output: core.ReadOnly,
			Capabilities: []string{"read", "work", "external-read"}}}
	parent.Spec.SetLead(true)
	run := func(step int, input string) (delegated *core.Delegated, refused *core.GateRefused) {
		emit := func(typ string, p any) error {
			switch v := p.(type) {
			case core.Delegated:
				delegated = &v
			case core.GateRefused:
				refused = &v
			}
			return nil
		}
		if err := e.delegate(parent, core.Delegate{Step: step, Input: json.RawMessage(input)}, emit); err != nil {
			t.Fatal(err)
		}
		return delegated, refused
	}
	thin := `{"goal":"Get a photo gallery of dogs","brief":"Call image_search once for pictures of dogs. Return the gallery block exactly as image_search returns it, unchanged. If a result has an off-putting or unrelated title, drop that line only. Do not use any other way to fetch pictures. If image_search is missing, say so.","tier":"helpers","scope":["."],"output":"read-only","verification":"The reply contains the gallery block returned by image_search.","capabilities":["external-read"]}`
	_, refused := run(1, thin)
	if refused == nil || !strings.Contains(strings.Join(refused.Reasons, " "), "too thin") {
		t.Fatalf("thin dog brief not refused for rewrite: %+v", refused)
	}
	rich := `{"goal":"8 varied dog photos as a gallery block","brief":"Context: the person asked to see pictures of dogs in chat. Task: call image_search once, query dogs, count 8, safe moderate. Inputs: no breed specified, vary breeds and settings. Tools: image_search only, no fallback, never invent an address. Constraints: real photographs only; drop collages, listicle thumbnails, duplicates and off-putting titles. Done when: 8 relevant varied pictures remain. Return: the gallery block exactly as returned, minus dropped lines. Blocked if: image_search is missing — say so instead of improvising.","tier":"helpers","scope":["."],"output":"read-only","verification":"The reply contains one gallery block with 8 pictures.","capabilities":["external-read"]}`
	delegated, refused := run(2, rich)
	if refused != nil || delegated == nil || len(delegated.Children) != 1 || delegated.Children[0].ID == "" {
		t.Fatalf("rich dog brief not admitted: delegated=%+v refused=%+v", delegated, refused)
	}
}
