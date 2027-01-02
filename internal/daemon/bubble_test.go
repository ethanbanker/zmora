package daemon

import (
	"os"
	"strings"
	"testing"
)

// Bubble collapse (Ethan screenshot Jan 1 2027, v0.2.53): the phone rule
// hid the orchestrator avatar, grid auto-placement then put the answer
// bubble in the 28px avatar column, and text wrapped one character per
// line. Bubbles stay pinned to their content column with avatar shown.
func TestBubblesPinnedToContentColumn(t *testing.T) {
	b, err := os.ReadFile("web/ui/ui.css")
	if err != nil {
		t.Fatal(err)
	}
	css := string(b)
	for _, want := range []string{
		".its>.i{display:block;grid-column:1}",
		".its-in{grid-column:2;width:auto;min-width:0;max-width:100%}",
		".mine{width:fit-content;min-width:0;overflow-wrap:break-word}",
		".worker-in{flex:1 1 auto;width:auto;min-width:0;max-width:100%}",
		".gc-bubble{grid-column:2;width:auto;min-width:0;max-width:100%}",
		"@media(max-width:560px){.its{grid-template-columns:28px minmax(0,1fr);max-width:100%}.its>.i{display:block;width:28px;height:28px}}",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("ui.css missing %q", want)
		}
	}
	// The pinning rules must come after the avatar-hiding phone rule.
	if strings.LastIndex(css, ".its-in{grid-column:2") < strings.LastIndex(css, ".its>.i{display:none}") {
		t.Error("bubble pinning must override the avatar-hiding phone rule")
	}
}

// Approval actions (Ethan screenshot Jan 1 2027, v0.2.55): the long
// always-allow label overflowed its narrow phone column, off-screen and
// under No. It stacks full-width below No/Yes and wraps anywhere.
func TestApprovalActionsStackOnPhone(t *testing.T) {
	b, err := os.ReadFile("web/ui/ui.css")
	if err != nil {
		t.Fatal(err)
	}
	css := string(b)
	for _, want := range []string{
		".answer .yes-btn,.answer .deny-btn,.answer .always-btn{min-width:0;max-width:100%;white-space:normal;overflow-wrap:anywhere}",
		".answer .always-btn{order:2;grid-column:1/-1;width:100%}",
		".answer .deny-btn{order:0;grid-column:1}",
		".answer .yes-btn{order:1;grid-column:2}",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("ui.css missing %q", want)
		}
	}
}
