package daemon

import (
	"os"
	"strings"
	"testing"
)

// Voice in chat is the browser's own speech, hidden where the browser
// has none: the buttons ship hidden and ui.js unhides each only when
// its API exists, so nobody is offered dictation that cannot work.
func TestVoiceButtonsGraceful(t *testing.T) {
	read := func(name string) string {
		b, err := os.ReadFile("web/ui/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	html, js := read("chat.html"), read("ui.js")
	for _, want := range []string{`data-dictate hidden`, `data-listen hidden`} {
		if !strings.Contains(html, want) {
			t.Errorf("chat.html missing %q", want)
		}
	}
	for _, want := range []string{
		"window.SpeechRecognition || window.webkitSpeechRecognition",
		`if (say && dictate && Rec)`,
		`"speechSynthesis" in window`,
		"speechSynthesis.cancel()",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("ui.js missing %q", want)
		}
	}
}
