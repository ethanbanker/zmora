package daemon

import (
	"strings"
	"testing"
)

func TestCardsAreDrawnFromData(t *testing.T) {
	facts := string(uiProse("Here:\n```facts\nThe van\nWhen | Saturday, 9:00\nWhere | see https://example.com/a\n```\nDone."))
	for _, w := range []string{"<p>Here:</p>", "<figcaption>The van</figcaption>", "<dt>When</dt><dd>Saturday, 9:00</dd>", `rel="noreferrer noopener nofollow"`, "<p>Done.</p>"} {
		if !strings.Contains(facts, w) {
			t.Errorf("no %s in %s", w, facts)
		}
	}
	chart := string(uiProse("```chart\nSpent\nMay | $1,000\nJune | $250.00\nJuly | $0\n```"))
	for _, w := range []string{`width="100.00"`, `width="25.00"`, `width="0.00"`, "<b>$1,000</b>", "<b>$250.00</b>"} {
		if !strings.Contains(chart, w) {
			t.Errorf("no %s in %s", w, chart)
		}
	}
	places := string(uiProse("```places\nLunch\nCaf\u00e9 Nord | Harbour Street 8, Bergen & more\n```"))
	for _, w := range []string{"<dt>Caf\u00e9 Nord</dt><dd>Harbour Street 8, Bergen &amp; more <a", `href="https://maps.apple.com/?q=Harbour+Street+8%2C+Bergen+%26+more"`, `rel="noreferrer noopener nofollow"`} {
		if !strings.Contains(places, w) {
			t.Errorf("no %s in %s", w, places)
		}
	}
	if !strings.Contains(string(uiProse("```chart\nA | 1 day\nB | 2 days\n```")), "<figure") {
		t.Error("1 day and 2 days are one unit")
	}
}

// What cannot be drawn as it is stays readable as it was written, whole.
func TestCardsThatDoNotFitStayText(t *testing.T) {
	for name, s := range map[string]string{
		"another language":     "```go\na | b\n```",
		"nothing in it":        "```facts\n```",
		"a title only":         "```facts\nTitle\n```",
		"a second title":       "```facts\nTitle\nMore\nA | b\n```",
		"no value":             "```facts\nA | \n```",
		"a long label":         "```facts\n" + strings.Repeat("x", cardLabel+1) + " | b\n```",
		"a long value":         "```facts\nA | " + strings.Repeat("x", cardValue+1) + "\n```",
		"too many":             "```facts\n" + strings.Repeat("A | b\n", cardRows+1) + "```",
		"one bar":              "```chart\nA | 1\n```",
		"all nothing":          "```chart\nA | 0\nB | 0\n```",
		"below nothing":        "```chart\nA | -1\nB | 2\n```",
		"read in two ways":     "```chart\nA | 1,5\nB | 2\n```",
		"a range":              "```chart\nA | 1-5\nB | 2\n```",
		"different units":      "```chart\nA | 5 kg\nB | 10 min\n```",
		"different currencies": "```chart\nA | $5\nB | \u20ac5\n```",
		"an endless number":    "```chart\nA | " + strings.Repeat("9", 400) + "\nB | 2\n```",
		"no number":            "```chart\nA | NaN\nB | Inf\n```",
	} {
		got := string(uiProse(s))
		if strings.Contains(got, "<figure") || !strings.Contains(got, `<pre class="code"`) {
			t.Errorf("%s: %s", name, got)
		}
	}
}

func TestAHostileCardGetsNothing(t *testing.T) {
	for _, s := range []string{
		"```facts\n<script>alert(1)</script>\n<img src=x onerror=alert(1)> | \"><script>alert(1)</script>\nB | [x](javascript:alert(1))\n```",
		"```chart\n<b onclick=x>\n<svg onload=alert(1)> | 5 <i>\n\"><script> | 6 <i>\n```",
		"```facts\"><script>\nA | b\n```",
		"```places\n\"><script>x</script> | \"><img src=x onerror=alert(1)>\nB | javascript:alert(1)\n```",
		"```facts\nA | <form action=/allow><button>Allow</button></form>\n```",
	} {
		got := string(uiProse(s))
		for _, bad := range []string{"<script", "<img", "<form", "<button", "<i>", "<b onclick", "<svg onload", `href="javascript`} {
			if strings.Contains(got, bad) {
				t.Errorf("%s got through: %s", bad, got)
			}
		}
	}
}

func FuzzCards(f *testing.F) {
	f.Add("A | 1\nB | 2")
	f.Add("T\n<a> | $1,000.5 x")
	f.Fuzz(func(t *testing.T, s string) {
		for _, k := range []string{"facts", "chart", "places"} {
			got := proseCard(k, strings.Split(uiPlain(s), "\n"))
			if strings.Contains(got, "NaN") && !strings.Contains(s, "NaN") || strings.Contains(got, "<script") {
				t.Fatal(got)
			}
		}
	})
}
