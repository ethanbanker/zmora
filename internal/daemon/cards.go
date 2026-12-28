package daemon

import (
	"fmt"
	"html/template"
	"math"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

const (
	cardRows  = 24
	cardLabel = 60 // letters
	cardValue = 160
)

// proseCard draws the block of an answer that starts with ```facts, ```chart or ```places. Each
// line is "label | value"; a first line without one is the title. What does not fit
// gives "", and the block is shown as it was written: a card never leaves anything out.
func proseCard(kind string, lines []string) string {
	if kind != "facts" && kind != "chart" && kind != "places" {
		return ""
	}
	type row struct {
		label, value string
		n            float64
	}
	var title string
	var rows []row
	most, unit := 0.0, ""
	for _, l := range lines {
		if l = strings.TrimSpace(l); l == "" {
			continue
		}
		label, value, ok := strings.Cut(l, "|")
		label, value = strings.TrimSpace(label), strings.TrimSpace(value)
		if !ok && title == "" && len(rows) == 0 {
			title = l
			continue
		}
		r := row{label: label, value: value}
		if !ok || label == "" || value == "" || len([]rune(label)) > cardLabel || len([]rune(value)) > cardValue || len(rows) == cardRows {
			return ""
		}
		if kind == "chart" {
			var u string
			// Bars of different things side by side would compare what cannot be compared.
			if r.n, u, ok = cardNumber(value); !ok || len(rows) > 0 && u != unit {
				return ""
			}
			unit = u
			most = math.Max(most, r.n)
		}
		rows = append(rows, r)
	}
	if len(rows) == 0 || len([]rune(title)) > cardValue || kind == "chart" && (len(rows) < 2 || most == 0) {
		return ""
	}
	var b strings.Builder
	b.WriteString(`<figure class="card-` + kind + `">`)
	if title != "" {
		b.WriteString("<figcaption>" + proseInline(title) + "</figcaption>")
	}
	b.WriteString("<dl>")
	for _, r := range rows {
		b.WriteString("<div><dt>" + template.HTMLEscapeString(r.label) + "</dt><dd>")
		switch kind {
		case "facts":
			b.WriteString(proseInline(r.value))
		case "places":
			// Only words go to the map, and only once it is pressed: a model makes up
			// coordinates, and a map in the page would tell somebody where they look.
			b.WriteString(template.HTMLEscapeString(r.value) + ` <a href="https://maps.apple.com/?q=` + url.QueryEscape(r.value) +
				`" target="_blank" rel="noreferrer noopener nofollow" aria-label="Open ` + template.HTMLEscapeString(r.label) + ` in Apple Maps">Open in Maps</a>`)
		default:
			// Every bar starts at nothing, and the number stands beside it as written.
			fmt.Fprintf(&b, `<svg viewBox="0 0 100 8" preserveAspectRatio="none" aria-hidden="true"><rect width="%.2f" height="8"/></svg><b>%s</b>`, 100*r.n/most, template.HTMLEscapeString(r.value))
		}
		b.WriteString("</dd></div>")
	}
	b.WriteString("</dl></figure>")
	return b.String()
}

var cardNumberRE = regexp.MustCompile(`^([^0-9.,+\-<>]{0,4})([0-9]{1,3}(?:,[0-9]{3})+(?:\.[0-9]+)?|[0-9]{1,15}(?:\.[0-9]+)?)(\s?[^0-9.,\s][^0-9]{0,11})?$`)

// cardNumber reads "$1,234.50", "12 %" or "38 min". A number that can be read in two
// ways, such as "1,5", or one below nothing is not drawn. The second value is its unit.
func cardNumber(s string) (float64, string, bool) {
	m := cardNumberRE.FindStringSubmatch(s)
	if m == nil {
		return 0, "", false
	}
	n, err := strconv.ParseFloat(strings.ReplaceAll(m[2], ",", ""), 64)
	return n, strings.TrimSpace(m[1]) + "|" + strings.TrimSuffix(strings.TrimSpace(m[3]), "s"), err == nil
}
