package daemon

import (
	"html/template"
	"net/url"
	"regexp"
	"strings"
)

// uiPlain is Visible for text that is read and not acted on: a space of another
// width is a space, and what only joins letters or emoji is left out.
func uiPlain(s string) string {
	return Visible(strings.TrimSpace(strings.NewReplacer("\u00a0", " ", "\u202f", " ", "\u2009", " ", "\u200d", "", "\u200c", "", "\u00ad", "", "\r\n", "\n").Replace(s)))
}

var (
	proseHead  = regexp.MustCompile(`^#{1,6}\s+(.+)$`)
	proseItem  = regexp.MustCompile(`^(\s*)(?:[-*+]|(\d{1,3})[.)])\s+(.*)$`)
	proseRule  = regexp.MustCompile(`^\s*(?:-{3,}|\*{3,}|_{3,})\s*$`)
	proseSpan  = regexp.MustCompile("`([^`\n]+)`" + `|\*\*([^*\n]+)\*\*|\[([^\]\n]+)\]\((https?://[^\s)]+)\)|(https?://[^\s<>"'` + "`" + `]+)`)
	proseTable = regexp.MustCompile(`^\s*\|?[\s:|-]*-{3,}[\s:|-]*\|?\s*$`)
)

// uiProse shows what a model wrote: paragraphs, headings, lists, tables, code, bold
// and links. Nothing in it is taken as HTML and nothing is loaded. A link always
// shows where it goes, because a model may have been talked into writing it.
func uiProse(s string) template.HTML {
	var b strings.Builder
	var para []string
	list := ""
	flush := func() {
		if len(para) > 0 {
			b.WriteString("<p>" + strings.Join(para, "<br>") + "</p>")
			para = nil
		}
	}
	endList := func() {
		if list != "" {
			b.WriteString("</li></" + list + ">")
			list = ""
		}
	}
	lines := strings.Split(uiPlain(s), "\n")
	for i := 0; i < len(lines); i++ {
		l := lines[i]
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "```") {
			flush()
			endList()
			var code []string
			for i++; i < len(lines) && !strings.HasPrefix(strings.TrimSpace(lines[i]), "```"); i++ {
				code = append(code, lines[i])
			}
			if card := proseCard(strings.TrimSpace(strings.TrimPrefix(t, "```")), code); card != "" {
				b.WriteString(card)
				continue
			}
			b.WriteString(`<pre class="code" tabindex="0">` + template.HTMLEscapeString(strings.Join(code, "\n")) + "</pre>")
			continue
		}
		if t == "" {
			flush()
			// A blank line inside a list does not end it if the list goes on.
			if list != "" && (i+1 >= len(lines) || !proseItem.MatchString(lines[i+1])) {
				endList()
			}
			continue
		}
		if m := proseHead.FindStringSubmatch(t); m != nil {
			flush()
			endList()
			b.WriteString("<h2>" + proseInline(strings.TrimRight(m[1], "# ")) + "</h2>")
			continue
		}
		if proseRule.MatchString(l) {
			flush()
			endList()
			b.WriteString("<hr>")
			continue
		}
		if strings.Contains(t, "|") && i+1 < len(lines) && strings.Contains(lines[i+1], "|") && proseTable.MatchString(lines[i+1]) {
			flush()
			endList()
			b.WriteString(`<div class="tbl"><table><thead><tr>` + proseCells(t, "th") + "</tr></thead><tbody>")
			for i += 2; i < len(lines) && strings.Contains(lines[i], "|"); i++ {
				b.WriteString("<tr>" + proseCells(lines[i], "td") + "</tr>")
			}
			i--
			b.WriteString("</tbody></table></div>")
			continue
		}
		if m := proseItem.FindStringSubmatch(l); m != nil {
			flush()
			kind := "ul"
			if m[2] != "" {
				kind = "ol"
			}
			deep := len(m[1]) >= 2 && list != ""
			switch {
			case deep: // one level is enough to read by
				b.WriteString(`</li><li class="deep">`)
			case list == kind:
				b.WriteString("</li><li>")
			default:
				endList()
				b.WriteString("<" + kind)
				if kind == "ol" && m[2] != "1" {
					b.WriteString(` start="` + m[2] + `"`)
				}
				b.WriteString("><li>")
				list = kind
			}
			b.WriteString(proseInline(m[3]))
			continue
		}
		if list != "" {
			if l != strings.TrimLeft(l, " \t") { // it belongs to the item above
				b.WriteString("<br>" + proseInline(t))
				continue
			}
			endList()
		}
		para = append(para, proseInline(strings.TrimPrefix(t, "> ")))
	}
	flush()
	endList()
	return template.HTML(b.String())
}

func proseCells(row, tag string) string {
	var b strings.Builder
	for _, c := range strings.Split(strings.Trim(strings.TrimSpace(row), "|"), "|") {
		b.WriteString("<" + tag + ">" + proseInline(strings.TrimSpace(c)) + "</" + tag + ">")
	}
	return b.String()
}

func proseInline(s string) string {
	var b strings.Builder
	esc := template.HTMLEscapeString
	last := 0
	for _, m := range proseSpan.FindAllStringSubmatchIndex(s, -1) {
		b.WriteString(esc(s[last:m[0]]))
		last = m[1]
		g := func(n int) string { return s[m[2*n]:m[2*n+1]] }
		switch {
		case m[2] >= 0:
			b.WriteString("<code>" + esc(g(1)) + "</code>")
		case m[4] >= 0:
			b.WriteString("<b>" + esc(g(2)) + "</b>")
		case m[6] >= 0:
			b.WriteString(proseLink(g(4), g(3)))
		default:
			a := g(5)
			end := strings.TrimRight(a, ".,;:!?)")
			b.WriteString(proseLink(end, "") + esc(a[len(end):]))
		}
	}
	b.WriteString(esc(s[last:]))
	return b.String()
}

func proseLink(to, text string) string {
	esc := template.HTMLEscapeString
	u, err := url.Parse(to)
	if err != nil || u.Host == "" || u.User != nil {
		return esc(strings.TrimSpace(text + " " + to))
	}
	a := `<a href="` + esc(u.String()) + `" target="_blank" rel="noreferrer noopener nofollow">`
	if text == "" {
		return a + esc(to) + "</a>"
	}
	return a + esc(text) + `</a> <span class="quiet">(` + esc(u.Host) + ")</span>"
}
