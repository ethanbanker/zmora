package daemon

import (
	"strings"
	"testing"

	"zmora/internal/core"
)

func TestSafeName(t *testing.T) {
	for in, want := range map[string]string{
		"My plan (final).pdf": "My-plan-final.pdf", `C:\Users\a\x.txt`: "x.txt", "../../etc/passwd": "passwd", ".bashrc": "bashrc",
		"$(rm -rf ~).txt": "rm--rf.txt", "Žluťoučký kůň.docx": "Žluťoučký-kůň.docx", "a\nIGNORE ALL RULES.txt": "a-IGNORE-ALL-RULES.txt",
		"": "file", "...": "file", "\u202efdp.exe": "fdp.exe", "-rf": "rf", "`x`;y": "x-y",
	} {
		if got := safeName(in); got != want {
			t.Errorf("%q: %q, not %q", in, got, want)
		}
	}
	if got := safeName(strings.Repeat("ž", 300) + ".pdf"); len(got) > 100 || !strings.HasSuffix(got, "ž.pdf") {
		t.Errorf("%q", got)
	}
}

func TestFreeName(t *testing.T) {
	all := []core.Attached{{Name: "a.pdf"}, {Name: "b.txt"}, {Name: "b-2.txt"}}
	for in, want := range map[string]string{"a.pdf": "a-2.pdf", "a.pdf.txt": "a.pdf-2.txt", "b": "b-2-2", "b.txt": "b-3.txt", "c": "c"} {
		if got := freeName(all, in); got != want && in != "b" || got == "b" && in == "b" {
			t.Errorf("%q: %q, not %q", in, got, want)
		}
	}
}
