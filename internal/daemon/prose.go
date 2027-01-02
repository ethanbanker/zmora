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
	proseSpan  = regexp.MustCompile("`([^`\n]+)`" + `|\*\*([^*\n]+)\*\*|!\[([^\]\n]*)\]\((https?://[^\s)]+)\)|\[([^\]\n]+)\]\((https?://[^\s)]+)\)|(https?://[^\s<>"'` + "`" + `]+)`)
	proseAlone = regexp.MustCompile(`^(?:!\[([^\]\n]*)\]\()?(https?://[^\s)]+)\)?$`)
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
			if strings.TrimSpace(strings.TrimPrefix(t, "```")) == "gallery" {
				if card := proseGallery(code); card != "" {
					b.WriteString(card)
					continue
				}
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
		if card := proseCardLine(t); card != "" {
			flush()
			endList()
			// Consecutive pictures or links group Muse-style: a photo
			// grid or a stack of link cards, never image after image.
			group := []string{t}
			for i+1 < len(lines) {
				next := strings.TrimSpace(lines[i+1])
				if next == "" || proseCardLine(next) == "" {
					break
				}
				group = append(group, next)
				i++
			}
			b.WriteString(proseCardGroup(group))
			continue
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
			b.WriteString(proseImage(g(4), g(3)))
		case m[10] >= 0:
			b.WriteString(proseLink(g(6), g(5)))
		default:
			a := g(7)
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

// proseCardLine: a link or image alone on its line becomes a rich card inline
// in chat. JS fills link cards from /preview/link; broken/private links keep
// the plain link inside as fallback.
func proseCardLine(t string) string {
	m := proseAlone.FindStringSubmatch(t)
	if m == nil {
		return ""
	}
	to := strings.TrimRight(m[2], ".,;:!?")
	u, err := url.Parse(to)
	if err != nil || !previewPublic(u) {
		return ""
	}
	esc := template.HTMLEscapeString
	if strings.HasPrefix(t, "![") || isImageURL(u) {
		return proseImage(to, m[1])
	}
	if embed := videoEmbed(u); embed != "" {
		return `<figure class="pv pv-video"><button type="button" class="pv-play" data-embed="` + esc(embed) + `" aria-label="Play video">▶</button><figcaption>` + proseLink(to, "") + `</figcaption></figure>`
	}
	return `<div class="pv pv-link" data-preview="` + esc(to) + `">` + proseLink(to, "") + `</div>`
}

func isImageURL(u *url.URL) bool {
	p := strings.ToLower(u.Path)
	for _, ext := range []string{".png", ".jpg", ".jpeg", ".gif", ".webp", ".avif"} {
		if strings.HasSuffix(p, ext) {
			return true
		}
	}
	return false
}

func proseImage(to, alt string) string {
	u, err := url.Parse(to)
	if err != nil || !previewPublic(u) {
		return proseLink(to, alt)
	}
	esc := template.HTMLEscapeString
	src := "/preview/image?u=" + url.QueryEscape(to)
	out := `<figure class="pv pv-img"><a href="` + esc(to) + `" target="_blank" rel="noreferrer noopener nofollow"><img loading="lazy" src="` + esc(src) + `" alt="` + esc(alt) + `" onerror="this.closest('figure').classList.add('pv-broken')"></a>`
	if alt != "" {
		out += "<figcaption>" + esc(alt) + " · " + esc(u.Host) + "</figcaption>"
	}
	return out + "</figure>"
}

// proseCardGroup draws consecutive card lines together: two or more
// pictures become a gallery grid, two or more links a grouped card stack,
// anything else keeps its single-card form.
func proseCardGroup(group []string) string {
	var imgs, links []string
	for _, t := range group {
		m := proseAlone.FindStringSubmatch(t)
		if m == nil {
			continue
		}
		to := strings.TrimRight(m[2], ".,;:!?")
		u, err := url.Parse(to)
		if err != nil {
			continue
		}
		if strings.HasPrefix(t, "![") || isImageURL(u) {
			imgs = append(imgs, t)
		} else if videoEmbed(u) == "" {
			links = append(links, t)
		}
	}
	if len(group) >= 2 && len(imgs) == len(group) {
		var rows []galleryRow
		for _, t := range imgs {
			m := proseAlone.FindStringSubmatch(t)
			to := strings.TrimRight(m[2], ".,;:!?")
			u, _ := url.Parse(to)
			rows = append(rows, galleryRow{Title: m[1], Thumb: to, Full: to, Source: to, Credit: u.Host})
		}
		return galleryHTML("", rows)
	}
	if len(group) >= 2 && len(links) == len(group) {
		var b strings.Builder
		b.WriteString(`<div class="pv-links">`)
		for _, t := range links {
			b.WriteString(proseCardLine(t))
		}
		b.WriteString("</div>")
		return b.String()
	}
	var b strings.Builder
	for _, t := range group {
		b.WriteString(proseCardLine(t))
	}
	return b.String()
}

type galleryRow struct{ Title, Thumb, Full, Source, Credit string }

// proseGallery draws a ```gallery block from image_search: a title line
// "query | N pictures", then "title | thumb | full | source | credit".
// Anything malformed or non-public gives "", and the block shows as text.
func proseGallery(lines []string) string {
	var title string
	var rows []galleryRow
	for _, l := range lines {
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		parts := strings.Split(l, "|")
		for i := range parts {
			parts[i] = strings.TrimSpace(parts[i])
		}
		if title == "" && len(rows) == 0 && len(parts) == 2 {
			title = parts[0] + " · " + parts[1]
			continue
		}
		if len(parts) != 5 || len(rows) >= 12 {
			return ""
		}
		r := galleryRow{parts[0], parts[1], parts[2], parts[3], parts[4]}
		for _, raw := range []string{r.Thumb, r.Full, r.Source} {
			u, err := url.Parse(raw)
			if err != nil || !previewPublic(u) {
				return ""
			}
		}
		rows = append(rows, r)
	}
	if len(rows) == 0 {
		return ""
	}
	return galleryHTML(title, rows)
}

func galleryHTML(title string, rows []galleryRow) string {
	esc := template.HTMLEscapeString
	var b strings.Builder
	b.WriteString(`<figure class="pv pv-gallery">`)
	if title != "" {
		b.WriteString(`<figcaption class="pv-gallery-head">` + esc(title) + "</figcaption>")
	}
	b.WriteString(`<div class="pv-grid">`)
	for _, r := range rows {
		thumb := "/preview/image?u=" + url.QueryEscape(r.Thumb)
		full := "/preview/image?u=" + url.QueryEscape(r.Full)
		b.WriteString(`<button type="button" class="pv-shot" data-full="` + esc(full) +
			`" data-title="` + esc(r.Title) + `" data-source="` + esc(r.Source) +
			`" data-credit="` + esc(r.Credit) + `" aria-label="` + esc(r.Title) + `">` +
			`<img loading="lazy" src="` + esc(thumb) + `" alt="` + esc(r.Title) +
			`" onerror="this.closest('.pv-shot').classList.add('pv-broken')">` +
			`<span class="pv-shot-cap">` + esc(r.Title) + "</span></button>")
	}
	b.WriteString("</div>")
	// Credits stay accessible without wallpapering the bubble: one quiet
	// Sources tap opens each picture's credit and source link (the
	// lightbox carries its own credit too).
	b.WriteString(`<details class="pv-gallery-src"><summary>Sources</summary><ul>`)
	for _, r := range rows {
		b.WriteString("<li>" + proseLink(r.Source, r.Credit) + "</li>")
	}
	b.WriteString("</ul></details></figure>")
	return b.String()
}
