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

// UI polish (Ethan screenshots Jan 1 2027, v0.2.56 dog gallery): worker
// rooms spawn minimized, the moth flutters (never under reduced motion),
// scrolling up hides the composer with an arrow back to the bottom, and
// gallery credits hide behind Sources.
func TestUIPolishJan1(t *testing.T) {
	read := func(name string) string {
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	chat := read("web/ui/chat.html")
	if strings.Contains(chat, `class="room" data-key="room-{{$u.T.ID}}"{{if $u.Working}} open{{end}}`) {
		t.Error("worker room still spawns open while working; it should spawn minimized")
	}
	for _, want := range []string{`class="room" data-key="room-{{$u.T.ID}}"`, "data-to-bottom", "tap to expand"} {
		if !strings.Contains(chat, want) {
			t.Errorf("chat.html missing %q", want)
		}
	}
	base := read("web/ui/base.html")
	for _, want := range []string{`class="wing wing-l"`, `class="wing wing-r"`} {
		if !strings.Contains(base, want) {
			t.Errorf("base.html moth missing %q", want)
		}
	}
	css := read("web/ui/ui.css")
	for _, want := range []string{
		"@media(prefers-reduced-motion:no-preference)",
		"animation:wing-l", "animation:wing-r",
		"@media(prefers-reduced-motion:reduce){.wing{animation:none!important",
		".say-hold.is-away{transform:translateY(calc(100% + 14px));opacity:0;pointer-events:none}",
		".to-bottom{position:fixed",
		".pv-shot-cap{opacity:0",
		".pv-shot:hover .pv-shot-cap,.pv-shot:focus-visible .pv-shot-cap{opacity:1}",
		".pv-gallery-src>summary",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("ui.css missing %q", want)
		}
	}
	js := read("web/ui/ui.js")
	for _, want := range []string{"data-to-bottom", "is-away", "bottomGap", "never hide while typing"} {
		if !strings.Contains(js, want) {
			t.Errorf("ui.js missing %q", want)
		}
	}
	gallery := string(uiProse("```gallery\ndogs | 2 pictures\nA dog | https://example.com/t1.jpg | https://example.com/f1.jpg | https://example.com/page1 | Ann · CC BY via Openverse\nB dog | https://example.com/t2.jpg | https://example.com/f2.jpg | https://example.com/page2 | Bob · CC0 via Wikimedia Commons\n```"))
	for _, want := range []string{`<details class="pv-gallery-src"><summary>Sources</summary>`, "Ann · CC BY via Openverse", "example.com/page2", `data-credit=`} {
		if !strings.Contains(gallery, want) {
			t.Errorf("gallery missing %q in %s", want, gallery)
		}
	}
	if strings.Contains(gallery, `<figcaption class="pv-gallery-src">`) {
		t.Error("gallery credits still wallpaper the bubble")
	}
}
