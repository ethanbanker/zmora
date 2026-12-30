package daemon

import (
	"os"
	"strings"
	"testing"
)

// Swipe hide/archive on iOS PWA (Ethan, Dec 30 2026): swipe right did
// nothing (link drag/callout/scroll takeover stole the gesture, pointer
// events alone were not enough) and the ... menu opened as a clipped,
// invisible box (the row's overflow:hidden cut it off). These invariants
// keep both fixed.
func TestSwipeGestureAndMenuNotClipped(t *testing.T) {
	read := func(name string) string {
		b, err := os.ReadFile("web/ui/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	js, css, html := read("ui.js"), read("ui.css"), read("chat.html")
	for _, want := range []string{
		// Touch is the primary path on iOS; pointercancel must not kill it.
		`e.pointerType === "touch"`,
		`document.addEventListener("touchmove"`,
		`{ passive: false }`, // touchmove can claim a horizontal gesture
		"setPointerCapture",
		`"dragstart"`, `"contextmenu"`, // no link drag / callout
		"at > 48",          // snap-open threshold
		".chat-menu[open]", // live swap must not replace an open menu/swipe
	} {
		if !strings.Contains(js, want) {
			t.Errorf("ui.js missing %q", want)
		}
	}
	for _, want := range []string{
		".chat-row:has(.chat-menu[open]){overflow:visible", // menu not clipped
		"top:calc(100% + 6px)",                             // menu below the row, in view
		".chat-menu.flip .chat-menu-body",                  // flips up near screen bottom
		"-webkit-user-drag:none",
		"-webkit-touch-callout:none",
		"touch-action:pan-y",
		"width:44px;height:44px", // ... tap target
	} {
		if !strings.Contains(css, want) {
			t.Errorf("ui.css missing %q", want)
		}
	}
	if !strings.Contains(html, `draggable="false"`) {
		t.Error("chat row link is still draggable")
	}
}
