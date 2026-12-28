package hand

import (
	"archive/zip"
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"image"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"io"
	"os"
	"os/exec"
	"path"
	"regexp"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/sys/unix"

	"zmora/internal/core"
)

// This runs inside the sandbox: this program again, as a reader of one file that nobody
// trusts. What a file is, is told from its bytes and never from its name.

const (
	readArg = "zmora-read" // argv[0]

	readPlain  = 30
	readNoPDF  = 31
	readLocked = 32
	readOld    = 33
	readPic    = 34
	readOther  = 35
	readNoOCR  = 36

	// These come with text.
	readSeen     = 40
	readSeenPart = 41

	maxPart = 200 << 20 // bytes of one unpacked part of an office file
)

var readWhy = map[int]string{
	readNoPDF:  "a PDF cannot be read on this machine before the program pdftotext is there (package poppler-utils)",
	readLocked: "it is locked with a password",
	readOld:    "it is in an old Office format; saved as .docx, .xlsx or .pptx it can be read",
	readPic:    "pictures of this kind cannot be read; as a JPEG or PNG it can",
	readNoOCR:  "it is made of pictures, and the words in them cannot be read on this machine before the program tesseract is there (package tesseract-ocr)",

	readSeen:     "read from a picture, so letters and numbers can be wrong; compare what matters with the original",
	readSeenPart: "read from pictures, so letters and numbers can be wrong, and only its first pages were read",
	readOther:    "it is not text, a PDF or an office document",
}

var errLocked = errors.New("locked")

// reader never returns.
func reader() {
	for what, most := range map[int]uint64{unix.RLIMIT_DATA: 2 << 30, unix.RLIMIT_FSIZE: 64 << 20, unix.RLIMIT_NPROC: 128, unix.RLIMIT_CPU: 50, unix.RLIMIT_CORE: 0} {
		if unix.Setrlimit(what, &unix.Rlimit{Cur: most, Max: most}) != nil {
			os.Exit(126)
		}
	}
	debug.SetMemoryLimit(1 << 30)
	os.Exit(readFile(path.Join(core.GivenDir, "file"), os.Stdout))
}

func readFile(name string, to io.Writer) int {
	f, err := os.Open(name)
	if err != nil {
		return 1
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return 1
	}
	head := make([]byte, 1024)
	n, _ := io.ReadFull(f, head)
	head = head[:n]
	has := func(s string) bool { return bytes.HasPrefix(head, []byte(s)) }
	switch {
	case bytes.Contains(head, []byte("%PDF-")):
		return readPDF(name, to)
	case has("PK\x03\x04"):
		z, err := zip.NewReader(f, fi.Size())
		if err != nil {
			return 1
		}
		w := bufio.NewWriter(&stopAt{to, MaxGivenText + 1})
		err = office(z, w)
		w.Flush()
		switch {
		case errors.Is(err, errKind):
			return readOther
		case err != nil && !errors.Is(err, errFull):
			return 1
		}
		return 0
	case has("\xd0\xcf\x11\xe0\xa1\xb1\x1a\xe1"):
		// The old formats, and also a new one with a password on it.
		all, _ := io.ReadAll(io.NewSectionReader(f, 0, fi.Size()))
		if bytes.Contains(all, []byte("E\x00n\x00c\x00r\x00y\x00p\x00t\x00e\x00d\x00P\x00a\x00c\x00k\x00a\x00g\x00e")) {
			return readLocked
		}
		return readOld
	case has("\x89PNG"), has("\xff\xd8\xff"), has("GIF8"):
		text, code := readPicture(io.NewSectionReader(f, 0, fi.Size()))
		io.WriteString(to, text)
		return code
	case has("RIFF") && bytes.Contains(head[:min(n, 16)], []byte("WEBP")), n > 12 && string(head[4:8]) == "ftyp" && (string(head[8:11]) == "hei" || string(head[8:12]) == "mif1"):
		return readPic
	}
	all, err := io.ReadAll(io.NewSectionReader(f, 0, fi.Size()))
	if err != nil {
		return 1
	}
	text, plain := asPlain(all)
	switch {
	case plain:
		return readPlain
	case text == "":
		return readOther
	}
	io.WriteString(to, text)
	return 0
}

// readPDF takes the text a PDF has, and looks at the pages that have none: scans.
func readPDF(name string, to io.Writer) int {
	bin, err := exec.LookPath("pdftotext")
	if err != nil {
		return readNoPDF
	}
	var out upTo
	var said bytes.Buffer
	c := exec.Command(bin, "-layout", "-enc", "UTF-8", name, "-")
	c.Stdout, c.Stderr = &out, &said
	if c.Run() != nil {
		if strings.Contains(said.String(), "password") {
			return readLocked
		}
		return 1
	}
	pages := strings.Split(strings.TrimSuffix(out.b.String(), "\f"), "\f")
	looked, code := 0, 0
	for i, p := range pages {
		if strings.TrimSpace(p) != "" || out.more {
			continue
		}
		if looked == maxLooks || time.Since(began) > lookTime {
			code = readSeenPart
			break
		}
		looked++
		text, got := lookAtPage(name, i+1)
		if got == readNoOCR {
			if strings.TrimSpace(out.b.String()) == "" {
				return readNoOCR
			}
			break
		}
		if strings.TrimSpace(text) != "" {
			pages[i], code = text, readSeen
		}
	}
	io.WriteString(to, strings.Join(pages, "\f"))
	if out.more {
		io.WriteString(to, " ") // one too many, so that it is told
	}
	return code
}

const (
	maxLooks  = 20               // pages of a scan
	lookTime  = 45 * time.Second // for all of them
	maxPixels = 60_000_000
	longSide  = 3000 // more does not read better
)

var began = time.Now()

func lookAtPage(name string, n int) (string, int) {
	bin, err := exec.LookPath("pdftoppm")
	if err != nil {
		return "", readNoOCR
	}
	at := strconv.Itoa(n)
	if exec.Command(bin, "-f", at, "-l", at, "-singlefile", "-gray", "-scale-to", "2400", "-png", name, "/tmp/page").Run() != nil {
		return "", 1
	}
	return look("/tmp/page.png")
}

// look has the words in a picture read. It turns a page that lies on its side.
func look(file string) (string, int) {
	bin, err := exec.LookPath("tesseract")
	if err != nil {
		return "", readNoOCR
	}
	langs := []string{}
	known, _ := exec.Command(bin, "--list-langs").Output()
	for _, l := range strings.Split(string(known), "\n")[1:] {
		if l = strings.TrimSpace(l); l != "" && l != "osd" && len(langs) < 4 {
			langs = append(langs, l)
		}
	}
	if len(langs) == 0 {
		return "", readNoOCR
	}
	var out upTo
	c := exec.Command(bin, file, "-", "-l", strings.Join(langs, "+"), "--psm", "1")
	c.Env = append(os.Environ(), "OMP_THREAD_LIMIT=2")
	c.Stdout = &out
	if c.Run() != nil {
		return "", 1
	}
	return strings.TrimRight(out.b.String(), "\f\n ") + "\n", readSeen
}

// readPicture draws the picture anew before anything else sees it: upright, grey, and no
// larger than it helps.
func readPicture(r *io.SectionReader) (string, int) {
	size, kind, err := image.DecodeConfig(r)
	if err != nil {
		return "", 1
	}
	if size.Width <= 0 || size.Height <= 0 || size.Width > maxPixels/size.Height {
		return "", 1
	}
	r.Seek(0, io.SeekStart)
	pic, _, err := image.Decode(r)
	if err != nil {
		return "", 1
	}
	turn := 1
	if kind == "jpeg" {
		head := make([]byte, 64<<10)
		n, _ := r.ReadAt(head, 0)
		turn = turned(head[:n])
	}
	f, err := os.Create("/tmp/picture.png")
	if err != nil {
		return "", 1
	}
	err = png.Encode(f, upright(pic, turn))
	if errors.Join(err, f.Close()) != nil {
		return "", 1
	}
	return look(f.Name())
}

// upright gives the picture as it is meant to be seen, on white where it is clear.
func upright(p image.Image, turn int) image.Image {
	b := p.Bounds()
	w, h := b.Dx(), b.Dy()
	step := max(1, float64(max(w, h))/longSide)
	sw, sh := max(1, int(float64(w)/step)), max(1, int(float64(h)/step))
	dw, dh := sw, sh
	if turn >= 5 {
		dw, dh = sh, sw
	}
	out := image.NewGray(image.Rect(0, 0, dw, dh))
	for y := range sh {
		y0 := int(float64(y) * step)
		y1 := min(h, max(y0+1, int(float64(y+1)*step)))
		for x := range sw {
			x0 := int(float64(x) * step)
			x1 := min(w, max(x0+1, int(float64(x+1)*step)))
			var sum, n uint32
			for yy := y0; yy < y1; yy++ {
				for xx := x0; xx < x1; xx++ {
					r, g, bl, a := p.At(b.Min.X+xx, b.Min.Y+yy).RGBA()
					sum += (299*r+587*g+114*bl)/1000>>8 + (0xffff-a)>>8
					n++
				}
			}
			dx, dy := x, y
			switch turn {
			case 2:
				dx = sw - 1 - x
			case 3:
				dx, dy = sw-1-x, sh-1-y
			case 4:
				dy = sh - 1 - y
			case 5:
				dx, dy = y, x
			case 6:
				dx, dy = sh-1-y, x
			case 7:
				dx, dy = sh-1-y, sw-1-x
			case 8:
				dx, dy = y, sw-1-x
			}
			out.SetGray(dx, dy, color.Gray{Y: uint8(min(255, sum/n))})
		}
	}
	return out
}

// turned is how a camera held the picture, 1 to 8, from the EXIF part of a JPEG. A phone
// stores most pictures lying on their side.
func turned(b []byte) int {
	i := bytes.Index(b, []byte("Exif\x00\x00"))
	if i < 0 || len(b) < i+14 {
		return 1
	}
	b = b[i+6:]
	var o binary.ByteOrder = binary.BigEndian
	if string(b[:2]) == "II" {
		o = binary.LittleEndian
	}
	at := int(o.Uint32(b[4:]))
	if at < 8 || at > len(b)-2 {
		return 1
	}
	n := int(o.Uint16(b[at:]))
	for at += 2; n > 0 && at+12 <= len(b); n, at = n-1, at+12 {
		if o.Uint16(b[at:]) == 0x0112 {
			if v := int(o.Uint16(b[at+8:])); v >= 1 && v <= 8 {
				return v
			}
			return 1
		}
	}
	return 1
}

// cp1252 is what Windows puts where Latin-1 has control characters.
var cp1252 = []rune("€\uFFFD‚ƒ„…†‡ˆ‰Š‹Œ\uFFFDŽ\uFFFD\uFFFD‘’“”•–—˜™š›œ\uFFFDžŸ")

// asPlain: UTF-8 is text as it is. UTF-16 and the old Windows letters are made UTF-8, or
// a list from Excel would look like rubbish.
func asPlain(b []byte) (text string, plain bool) {
	if len(b) >= 2 && (b[0] == 0xff && b[1] == 0xfe || b[0] == 0xfe && b[1] == 0xff) {
		u := make([]uint16, 0, len(b)/2)
		for i := 2; i+1 < len(b); i += 2 {
			lo, hi := b[i], b[i+1]
			if b[0] == 0xfe {
				lo, hi = hi, lo
			}
			u = append(u, uint16(hi)<<8|uint16(lo))
		}
		return string(utf16.Decode(u)), false
	}
	odd := 0
	for _, c := range b {
		if c == 0 {
			return "", false
		}
		if c < 32 && c != '\n' && c != '\r' && c != '\t' && c != '\f' && c != 27 {
			odd++
		}
	}
	if utf8.Valid(b) {
		return "", true
	}
	if odd > len(b)/100 {
		return "", false
	}
	var s strings.Builder
	for _, c := range b {
		if c >= 0x80 && c < 0xa0 {
			s.WriteRune(cp1252[c-0x80])
		} else {
			s.WriteRune(rune(c))
		}
	}
	return s.String(), false
}

var (
	errKind = errors.New("not an office file")
	errFull = errors.New("full")
)

// stopAt ends the reading once there is more than anybody keeps.
type stopAt struct {
	w    io.Writer
	left int
}

func (s *stopAt) Write(p []byte) (int, error) {
	if s.left -= len(p); s.left < 0 {
		s.w.Write(p[:max(0, len(p)+s.left)])
		return 0, errFull
	}
	return s.w.Write(p)
}

func office(z *zip.Reader, w *bufio.Writer) error {
	parts := map[string]*zip.File{}
	for _, f := range z.File {
		parts[f.Name] = f
	}
	switch {
	case parts["word/document.xml"] != nil:
		for _, n := range []string{"word/document.xml", "word/footnotes.xml", "word/endnotes.xml", "word/comments.xml"} {
			if parts[n] == nil {
				continue
			}
			if n != "word/document.xml" {
				w.WriteString("\n[" + strings.TrimSuffix(path.Base(n), ".xml") + "]\n")
			}
			if err := flow(parts[n], w); err != nil {
				return err
			}
		}
		return nil
	case parts["xl/workbook.xml"] != nil:
		return sheets(parts, w)
	case parts["ppt/presentation.xml"] != nil:
		return slides(parts, w)
	case parts["content.xml"] != nil && parts["mimetype"] != nil:
		return flow(parts["content.xml"], w)
	}
	return errKind
}

// walk reads one part token by token.
func walk(f *zip.File, do func(xml.Token) error) error {
	if f == nil {
		return nil
	}
	r, err := f.Open()
	if err != nil {
		return err
	}
	defer r.Close()
	d := xml.NewDecoder(io.LimitReader(r, maxPart))
	for {
		t, err := d.Token()
		if err == io.EOF {
			return nil
		} else if err != nil {
			return err
		}
		if err := do(t); err != nil {
			return err
		}
	}
}

func attr(e xml.StartElement, name string) string {
	for _, a := range e.Attr {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

// flow is the running text of a document: a line for a paragraph, and for a row of a
// table. Text that was struck out in a change is not in the elements it reads.
func flow(f *zip.File, w *bufio.Writer) error {
	depth, on := 0, 0 // in cells; in elements that hold text
	open := false     // OpenDocument has text in its paragraphs directly
	return walk(f, func(t xml.Token) (err error) {
		switch t := t.(type) {
		case xml.StartElement:
			odf := strings.Contains(t.Name.Space, "opendocument")
			switch t.Name.Local {
			case "t":
				on++
			case "p", "h":
				if odf {
					on, open = on+1, true
				}
			case "tab":
				if !odf || on > 0 {
					err = w.WriteByte('\t')
				}
			case "s":
				if odf {
					n, _ := strconv.Atoi(attr(t, "c"))
					_, err = w.WriteString(strings.Repeat(" ", min(max(n, 1), 200)))
				}
			case "br", "cr", "line-break":
				err = w.WriteByte('\n')
			case "tc", "table-cell":
				depth++
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "t":
				on--
			case "p", "h":
				if open && on > 0 {
					on--
				}
				if depth > 0 {
					err = w.WriteByte(' ')
				} else {
					err = w.WriteByte('\n')
				}
			case "tc", "table-cell":
				depth--
				err = w.WriteByte('\t')
			case "tr", "table-row":
				err = w.WriteByte('\n')
			}
		case xml.CharData:
			if on > 0 {
				_, err = w.Write(t)
			}
		}
		return err
	})
}

var slideRE = regexp.MustCompile(`^ppt/slides/slide(\d+)\.xml$`)

func slides(parts map[string]*zip.File, w *bufio.Writer) error {
	var ns []int
	for n := range parts {
		if m := slideRE.FindStringSubmatch(n); m != nil {
			i, _ := strconv.Atoi(m[1])
			ns = append(ns, i)
		}
	}
	slices.Sort(ns)
	for _, n := range ns {
		w.WriteString("=== Slide " + strconv.Itoa(n) + " ===\n")
		if err := flow(parts["ppt/slides/slide"+strconv.Itoa(n)+".xml"], w); err != nil {
			return err
		}
		if err := w.WriteByte('\n'); err != nil {
			return err
		}
	}
	return nil
}

// sheets writes every sheet as rows with tabs, each with its number, so that a cell can be
// named. A date is stored as a count of days; it is written as a date, or a model takes
// it for an amount.
func sheets(parts map[string]*zip.File, w *bufio.Writer) error {
	type sheet struct{ name, rel, state string }
	var list []sheet
	from := time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC)
	if err := walk(parts["xl/workbook.xml"], func(t xml.Token) error {
		if e, ok := t.(xml.StartElement); ok {
			switch e.Name.Local {
			case "sheet":
				list = append(list, sheet{attr(e, "name"), attr(e, "id"), attr(e, "state")})
			case "workbookPr":
				if v := attr(e, "date1904"); v == "1" || v == "true" {
					from = time.Date(1904, 1, 1, 0, 0, 0, 0, time.UTC)
				}
			}
		}
		return nil
	}); err != nil {
		return err
	}
	at := map[string]string{}
	if err := walk(parts["xl/_rels/workbook.xml.rels"], func(t xml.Token) error {
		if e, ok := t.(xml.StartElement); ok && e.Name.Local == "Relationship" {
			to := attr(e, "Target")
			if !strings.HasPrefix(to, "/") {
				to = "xl/" + to
			}
			at[attr(e, "Id")] = strings.TrimPrefix(path.Clean(to), "/")
		}
		return nil
	}); err != nil {
		return err
	}
	var words []string
	size := 0
	var cur strings.Builder
	in, sound := false, 0
	if err := walk(parts["xl/sharedStrings.xml"], func(t xml.Token) error {
		switch t := t.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "si":
				cur.Reset()
			case "t":
				in = true
			case "rPh": // how it is said, in Japanese
				sound++
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "si":
				if size += cur.Len(); size > maxPart {
					return errFull
				}
				words = append(words, oneLine(cur.String()))
			case "t":
				in = false
			case "rPh":
				sound--
			}
		case xml.CharData:
			if in && sound == 0 {
				cur.Write(t)
			}
		}
		return nil
	}); err != nil {
		return err
	}
	dates, err := dateStyles(parts["xl/styles.xml"])
	if err != nil {
		return err
	}
	for _, s := range list {
		f := parts[at[s.rel]]
		if f == nil {
			continue
		}
		w.WriteString("=== Sheet: " + oneLine(s.name) + " ===")
		if s.state == "hidden" || s.state == "veryHidden" {
			w.WriteString(" (hidden)")
		}
		w.WriteString("\n")
		col, next, kind, style, val := 0, 0, "", 0, strings.Builder{}
		in, row := false, 0
		if err := walk(f, func(t xml.Token) (err error) {
			switch t := t.(type) {
			case xml.StartElement:
				switch t.Name.Local {
				case "row":
					row++
					if n, e := strconv.Atoi(attr(t, "r")); e == nil {
						row = n
					}
					next = 0
					_, err = w.WriteString(strconv.Itoa(row) + ":")
				case "c":
					kind = attr(t, "t")
					style, _ = strconv.Atoi(attr(t, "s"))
					if col = column(attr(t, "r")); col < 0 {
						col = next
					}
					val.Reset()
				case "v", "t":
					in = true
				}
			case xml.EndElement:
				switch t.Name.Local {
				case "v", "t":
					in = false
				case "c":
					// Letters and not empty places: a cell far to the right costs nothing.
					v := val.String()
					switch n, e := strconv.Atoi(v); {
					case kind == "s" && e == nil && n >= 0 && n < len(words):
						v = words[n]
					case kind == "b":
						v = map[string]string{"1": "TRUE", "0": "FALSE"}[v]
					case (kind == "" || kind == "n") && dates[style]:
						v = dated(v, from)
					}
					if next = col + 1; v != "" {
						_, err = w.WriteString("\t" + letters(col) + "=" + oneLine(v))
					}
				case "row":
					err = w.WriteByte('\n')
				}
			case xml.CharData:
				if in {
					val.Write(t)
				}
			}
			return err
		}); err != nil {
			return err
		}
	}
	return nil
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// column is the place of a cell such as BC12, from 0, or -1.
func column(ref string) int {
	n := 0
	for _, c := range ref {
		if c < 'A' || c > 'Z' {
			break
		}
		if n = n*26 + int(c-'A') + 1; n > 1<<20 {
			return -1
		}
	}
	return n - 1
}

func letters(n int) string {
	s := ""
	for n++; n > 0; n = (n - 1) / 26 {
		s = string(rune('A'+(n-1)%26)) + s
	}
	return s
}

func dated(v string, from time.Time) string {
	n, err := strconv.ParseFloat(v, 64)
	if err != nil || n < 0 || n > 3_000_000 {
		return v
	}
	at := from.Add(time.Duration(n*86400+0.5) * time.Second)
	switch {
	case n < 1:
		return at.Format("15:04:05")
	case n == float64(int64(n)):
		return at.Format("2006-01-02")
	}
	return at.Format("2006-01-02 15:04:05")
}

var notDate = regexp.MustCompile(`"[^"]*"|\\.|\[[^\]]*\]|_.|\*.`)

// dateStyles are the cell styles that show a number as a date or a time.
func dateStyles(f *zip.File) (map[int]bool, error) {
	custom, out, in, n := map[int]bool{}, map[int]bool{}, false, 0
	err := walk(f, func(t xml.Token) error {
		switch t := t.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "numFmt":
				id, _ := strconv.Atoi(attr(t, "numFmtId"))
				custom[id] = strings.ContainsAny(strings.ToLower(notDate.ReplaceAllString(attr(t, "formatCode"), "")), "ymdhs")
			case "cellXfs":
				in = true
			case "xf":
				if in {
					id, _ := strconv.Atoi(attr(t, "numFmtId"))
					out[n] = custom[id] || id >= 14 && id <= 22 || id >= 45 && id <= 47
					n++
				}
			}
		case xml.EndElement:
			if t.Name.Local == "cellXfs" {
				in = false
			}
		}
		return nil
	})
	return out, err
}
