package office

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"strings"
)

// PDF makes a PDF from markdown with the core Helvetica family every
// reader carries, so no font is embedded and nothing is downloaded.
// Text outside WinAnsi (most European languages are in) is
// transliterated where a plain spelling exists, else shown as ? —
// the Word document keeps everything, and the tool says so.
func PDF(title, md string) ([]byte, error) {
	blocks := Parse(md)
	d := &pdfDoc{}
	if t := TitleOf(title, blocks); t != "" {
		d.line([]pdfSeg{{text: t, font: "F2", size: 22}}, 0, 30)
		d.gap(6)
		if len(blocks) > 0 && blocks[0].Kind == "heading" && Plain(blocks[0].Text) == t {
			blocks = blocks[1:]
		}
	}
	number := 0
	for _, b := range blocks {
		if b.Kind != "number" {
			number = 0
		}
		switch b.Kind {
		case "heading":
			size := []float64{18, 15, 13, 12, 11, 11}[min(b.Level, 6)-1]
			d.gap(10)
			d.wrap(Runs(b.Text), size, "F2", 0, size*1.35)
			d.gap(2)
		case "bullet", "number":
			mark := "•  "
			if b.Kind == "number" {
				number++
				mark = fmt.Sprintf("%d.  ", number)
			}
			indent := 18 + float64(b.Level)*18
			d.wrap(append([]Run{{Text: mark}}, Runs(b.Text)...), 11, "F1", indent, 15, indent)
		case "quote":
			d.wrap(Runs(b.Text), 11, "F3", 24, 15)
			d.gap(4)
		case "code":
			for _, line := range strings.Split(b.Text, "\n") {
				d.line([]pdfSeg{{text: line, font: "F4", size: 9.5}}, 12, 13)
			}
			d.gap(4)
		case "rule":
			d.rule()
		case "table":
			d.table(b.Rows)
		default:
			d.wrap(Runs(b.Text), 11, "F1", 0, 15)
			d.gap(4)
		}
	}
	return d.bytes(TitleOf(title, Parse(md))), nil
}

const (
	pdfW, pdfH = 612.0, 792.0 // US Letter
	pdfMargin  = 72.0
	pdfTextW   = pdfW - 2*pdfMargin
	pdfTop     = pdfH - pdfMargin
	pdfBottom  = pdfMargin
)

type pdfSeg struct {
	text string
	font string
	size float64
	x    float64
}

type pdfDoc struct {
	pages [][]string // content stream lines per page
	y     float64
}

func (d *pdfDoc) page() {
	d.pages = append(d.pages, nil)
	d.y = pdfTop
}

func (d *pdfDoc) room(need float64) {
	if len(d.pages) == 0 {
		d.page()
	}
	if d.y-need < pdfBottom {
		d.page()
	}
}

func (d *pdfDoc) gap(n float64) {
	if len(d.pages) == 0 {
		d.page()
	}
	d.y -= n
}

func (d *pdfDoc) emit(s string) {
	d.pages[len(d.pages)-1] = append(d.pages[len(d.pages)-1], s)
}

// line draws one line of segments at the current height.
func (d *pdfDoc) line(segs []pdfSeg, indent, leading float64) {
	d.room(leading)
	d.y -= leading
	var b strings.Builder
	for i, s := range segs {
		text := s.text
		if i < len(segs)-1 {
			text += " " // so copying text out keeps its spaces
		}
		fmt.Fprintf(&b, "BT /%s %.1f Tf %.1f %.1f Td (%s) Tj ET\n", s.font, s.size, pdfMargin+indent+s.x, d.y, pdfText(text))
	}
	d.emit(b.String())
}

// wrap lays runs out word by word; hang is the indent wrapped lines
// keep (a bullet's text lines up under itself).
func (d *pdfDoc) wrap(runs []Run, size float64, base string, indent, leading float64, hang ...float64) {
	type word struct {
		text, font string
		w          float64
	}
	var words []word
	for _, r := range runs {
		font := base
		switch {
		case r.Code:
			font = "F4"
		case r.Bold && r.Italic:
			font = "F5"
		case r.Bold:
			font = "F2"
		case r.Italic:
			font = "F3"
		}
		for _, w := range strings.Fields(r.Text) {
			words = append(words, word{w, font, textWidth(w, size, font)})
		}
		if r.Link != "" && r.Link != r.Text {
			t := "(" + r.Link + ")"
			words = append(words, word{t, base, textWidth(t, size, base)})
		}
	}
	if len(words) == 0 {
		return
	}
	space := textWidth(" ", size, base)
	avail := pdfTextW - indent
	var segs []pdfSeg
	x := 0.0
	flush := func() {
		if len(segs) > 0 {
			d.line(segs, indent, leading)
			segs = nil
		}
		if len(hang) > 0 {
			indent = hang[0]
			avail = pdfTextW - indent
		}
		x = 0
	}
	for _, w := range words {
		if x > 0 && x+space+w.w > avail {
			flush()
		}
		if x > 0 {
			x += space
		}
		// A word wider than the page is cut by characters rather
		// than run off the edge.
		for w.w > avail && len(w.text) > 1 {
			cut := len(w.text) - 1
			for cut > 1 && textWidth(w.text[:cut], size, w.font) > avail {
				cut--
			}
			d.line([]pdfSeg{{text: w.text[:cut], font: w.font, size: size}}, indent, leading)
			w.text = w.text[cut:]
			w.w = textWidth(w.text, size, w.font)
			if len(hang) > 0 {
				indent = hang[0]
				avail = pdfTextW - indent
			}
		}
		segs = append(segs, pdfSeg{text: w.text, font: w.font, size: size, x: x})
		x += w.w
	}
	flush()
}

func (d *pdfDoc) rule() {
	d.room(14)
	d.y -= 8
	d.emit(fmt.Sprintf("0.7 g %.1f %.1f m %.1f %.1f l S 0 g\n", pdfMargin, d.y, pdfW-pdfMargin, d.y))
	d.y -= 6
}

func (d *pdfDoc) table(rows [][]string) {
	if len(rows) == 0 {
		return
	}
	cols := 0
	for _, r := range rows {
		cols = max(cols, len(r))
	}
	weight := make([]float64, cols)
	for _, r := range rows {
		for c := 0; c < cols && c < len(r); c++ {
			weight[c] = max(weight[c], min(float64(len([]rune(Plain(r[c])))), 40))
		}
	}
	total := 0.0
	for _, w := range weight {
		total += max(w, 4)
	}
	widths := make([]float64, cols)
	for c := range widths {
		widths[c] = pdfTextW * max(weight[c], 4) / total
	}
	d.gap(4)
	for i, row := range rows {
		font := "F1"
		if i == 0 {
			font = "F2"
		}
		// Wrap each cell to its column, then draw the row's lines.
		cells := make([][]string, cols)
		lines := 1
		for c := 0; c < cols; c++ {
			text := ""
			if c < len(row) {
				text = Plain(row[c])
			}
			cells[c] = wrapPlain(text, widths[c]-8, 10, font)
			lines = max(lines, len(cells[c]))
		}
		for l := 0; l < lines; l++ {
			d.room(14)
			d.y -= 14
			x := pdfMargin
			var b strings.Builder
			for c := 0; c < cols; c++ {
				if l < len(cells[c]) && cells[c][l] != "" {
					fmt.Fprintf(&b, "BT /%s 10 Tf %.1f %.1f Td (%s) Tj ET\n", font, x+4, d.y, pdfText(cells[c][l]))
				}
				x += widths[c]
			}
			d.emit(b.String())
		}
		if i == 0 {
			d.room(6)
			d.y -= 4
			d.emit(fmt.Sprintf("0.7 g %.1f %.1f m %.1f %.1f l S 0 g\n", pdfMargin, d.y, pdfW-pdfMargin, d.y))
			d.y -= 2
		}
	}
	d.gap(6)
}

func wrapPlain(text string, avail, size float64, font string) []string {
	var lines []string
	cur := ""
	for _, w := range strings.Fields(text) {
		if cur != "" && textWidth(cur+" "+w, size, font) > avail {
			lines = append(lines, cur)
			cur = w
		} else if cur == "" {
			cur = w
		} else {
			cur += " " + w
		}
	}
	if cur != "" || len(lines) == 0 {
		lines = append(lines, cur)
	}
	return lines
}

func (d *pdfDoc) bytes(title string) []byte {
	if len(d.pages) == 0 {
		d.page()
	}
	// Objects: 1 catalog, 2 pages, 3-7 fonts, 8 info, then per page
	// a page object and its content stream.
	var objs []string
	fonts := []string{"Helvetica", "Helvetica-Bold", "Helvetica-Oblique", "Courier", "Helvetica-BoldOblique"}
	kids := make([]string, len(d.pages))
	for i := range d.pages {
		kids[i] = fmt.Sprintf("%d 0 R", 9+2*i)
	}
	objs = append(objs,
		"<< /Type /Catalog /Pages 2 0 R >>",
		fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), len(d.pages)),
	)
	for _, f := range fonts {
		objs = append(objs, fmt.Sprintf("<< /Type /Font /Subtype /Type1 /BaseFont /%s /Encoding /WinAnsiEncoding >>", f))
	}
	objs = append(objs, fmt.Sprintf("<< /Title (%s) /Creator (Zmora) >>", pdfText(title)))
	fontRes := "<< /F1 3 0 R /F2 4 0 R /F3 5 0 R /F4 6 0 R /F5 7 0 R >>"
	for i, lines := range d.pages {
		foot := fmt.Sprintf("%d / %d", i+1, len(d.pages))
		content := strings.Join(lines, "") +
			fmt.Sprintf("0.5 g BT /F1 9 Tf %.1f 40 Td (%s) Tj ET 0 g\n", pdfW/2-textWidth(foot, 9, "F1")/2, foot)
		var z bytes.Buffer
		zw := zlib.NewWriter(&z)
		zw.Write([]byte(content))
		zw.Close()
		objs = append(objs,
			fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %.0f %.0f] /Resources << /Font %s >> /Contents %d 0 R >>",
				pdfW, pdfH, fontRes, 10+2*i),
			fmt.Sprintf("<< /Length %d /Filter /FlateDecode >>\nstream\n%s\nendstream", z.Len(), z.String()),
		)
	}
	var out bytes.Buffer
	out.WriteString("%PDF-1.4\n%\xe2\xe3\xcf\xd3\n")
	offsets := make([]int, len(objs)+1)
	for i, o := range objs {
		offsets[i+1] = out.Len()
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for i := 1; i <= len(objs); i++ {
		fmt.Fprintf(&out, "%010d 00000 n \n", offsets[i])
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root 1 0 R /Info 8 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	return out.Bytes()
}

// helvetica widths in thousandths of an em, ASCII 32-126.
var helvetica = []int{
	278, 278, 355, 556, 556, 889, 667, 191, 333, 333, 389, 584, 278, 333, 278, 278,
	556, 556, 556, 556, 556, 556, 556, 556, 556, 556, 278, 278, 584, 584, 584, 556,
	1015, 667, 667, 722, 722, 667, 611, 778, 722, 278, 500, 667, 556, 833, 722, 778,
	667, 778, 722, 667, 611, 722, 667, 944, 667, 667, 611, 278, 278, 278, 469, 556,
	333, 556, 556, 500, 556, 556, 278, 556, 556, 222, 222, 500, 222, 833, 556, 556,
	556, 556, 333, 500, 278, 556, 500, 722, 500, 500, 500, 334, 260, 334, 584,
}

func textWidth(s string, size float64, font string) float64 {
	w := 0.0
	for _, r := range pdfRunes(s) {
		switch {
		case font == "F4":
			w += 600
		case r >= 32 && r <= 126:
			w += float64(helvetica[r-32])
		default:
			w += 556
		}
	}
	if font == "F2" || font == "F5" {
		w *= 1.03
	}
	return w * size / 1000
}

// pdfRunes is s as WinAnsi code points, transliterated.
func pdfRunes(s string) []rune {
	var out []rune
	for _, r := range s {
		switch r {
		case '‘', '’', '‚':
			out = append(out, '\'')
		case '“', '”', '„':
			out = append(out, '"')
		case '–':
			out = append(out, 0x96)
		case '—':
			out = append(out, 0x97)
		case '•':
			out = append(out, 0x95)
		case '…':
			out = append(out, 0x85)
		case '€':
			out = append(out, 0x80)
		case '™':
			out = append(out, 0x99)
		case '→':
			out = append(out, '-', '>')
		case '←':
			out = append(out, '<', '-')
		case '✓', '✔':
			out = append(out, '[', 'x', ']')
		case '\t':
			out = append(out, ' ', ' ', ' ', ' ')
		default:
			if r >= 32 && r <= 255 && r != 0x7f {
				out = append(out, r)
			} else if r == '\n' {
				out = append(out, ' ')
			} else {
				out = append(out, '?')
			}
		}
	}
	return out
}

func pdfText(s string) string {
	var b strings.Builder
	for _, r := range pdfRunes(s) {
		switch {
		case r == '(' || r == ')' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r > 126:
			fmt.Fprintf(&b, "\\%03o", r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}
