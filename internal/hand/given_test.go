package hand

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"hash/crc32"
	"image"
	"image/jpeg"
	"image/png"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"zmora/internal/core"
)

func zipped(parts ...string) []byte {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for i := 0; i < len(parts); i += 2 {
		w, _ := z.Create(parts[i])
		w.Write([]byte(parts[i+1]))
	}
	z.Close()
	return b.Bytes()
}

// aPDF is a page with one line on it.
func aPDF(line string) []byte {
	var b bytes.Buffer
	var at []int
	text := "BT /F1 12 Tf 72 720 Td (" + line + ") Tj ET"
	b.WriteString("%PDF-1.4\n")
	for i, o := range []string{"<</Type/Catalog/Pages 2 0 R>>", "<</Type/Pages/Kids[3 0 R]/Count 1>>",
		"<</Type/Page/Parent 2 0 R/MediaBox[0 0 612 792]/Contents 4 0 R/Resources<</Font<</F1 5 0 R>>>>>>",
		fmt.Sprintf("<</Length %d>>stream\n%s\nendstream", len(text), text), "<</Type/Font/Subtype/Type1/BaseFont/Helvetica>>"} {
		at = append(at, b.Len())
		fmt.Fprintf(&b, "%d 0 obj%s endobj\n", i+1, o)
	}
	x := b.Len()
	b.WriteString("xref\n0 6\n0000000000 65535 f \n")
	for _, n := range at {
		fmt.Fprintf(&b, "%010d 00000 n \n", n)
	}
	fmt.Fprintf(&b, "trailer<</Size 6/Root 1 0 R>>\nstartxref\n%d\n%%%%EOF\n", x)
	return b.Bytes()
}

func sumOf(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

func (b *bench) give(file []byte) GivenText {
	b.t.Helper()
	out, err := b.c.Give(context.Background(), sumOf(file), file)
	if err != nil {
		b.t.Fatal(err)
	}
	return out
}

const wordNS = ` xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"`

func aSheet() []byte {
	return zipped(
		"xl/workbook.xml", `<workbook xmlns:r="r"><sheets><sheet name="Costs" r:id="rId1"/><sheet name="Old" state="hidden" r:id="rId2"/></sheets></workbook>`,
		"xl/_rels/workbook.xml.rels", `<Relationships><Relationship Id="rId1" Target="worksheets/sheet1.xml"/><Relationship Id="rId2" Target="/xl/worksheets/sheet2.xml"/></Relationships>`,
		"xl/sharedStrings.xml", `<sst><si><t>Rent</t></si><si><r><t>Pow</t></r><r><t>er</t></r></si></sst>`,
		"xl/styles.xml", `<styleSheet><numFmts><numFmt numFmtId="170" formatCode="dd/mm/yyyy"/><numFmt numFmtId="171" formatCode="0.00&quot; days&quot;"/></numFmts><cellXfs><xf numFmtId="0"/><xf numFmtId="170"/><xf numFmtId="171"/></cellXfs></styleSheet>`,
		"xl/worksheets/sheet1.xml", `<worksheet><sheetData><row r="1"><c r="A1" t="s"><v>0</v></c><c r="B1"><v>1250.5</v></c><c r="AB1" s="1"><v>46023</v></c></row><row r="4"><c r="A4" t="s"><v>1</v></c><c r="B4" s="2"><f>SUM(B1)</f><v>3</v></c></row></sheetData></worksheet>`,
		"xl/worksheets/sheet2.xml", `<worksheet><sheetData><row><c t="inlineStr"><is><t>kept</t></is></c></row></sheetData></worksheet>`)
}

func TestWhatIsReadOfAFile(t *testing.T) {
	b := newBench(t, nil)
	utf16 := []byte{0xff, 0xfe}
	for _, c := range "name;caf\u00e9" {
		utf16 = append(utf16, byte(c), byte(c>>8))
	}
	word := zipped("word/document.xml", `<w:document`+wordNS+`><w:body><w:p><w:r><w:t>Dear </w:t></w:r><w:r><w:t>Ann,</w:t></w:r></w:p><w:tbl><w:tr><w:tc><w:p><w:r><w:t>a</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>b</w:t></w:r></w:p></w:tc></w:tr></w:tbl><w:p><w:del><w:r><w:delText>struck</w:delText></w:r></w:del></w:p></w:body></w:document>`,
		"word/comments.xml", `<w:comments`+wordNS+`><w:comment><w:p><w:r><w:t>too long</w:t></w:r></w:p></w:comment></w:comments>`)
	odt := zipped("mimetype", "application/vnd.oasis.opendocument.text", "content.xml", `<o:d xmlns:o="urn:oasis:names:tc:opendocument:xmlns:office:1.0" xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0"><text:p>One <text:span>two</text:span></text:p><text:p>three</text:p></o:d>`)
	slides := zipped("ppt/presentation.xml", "<p/>", "ppt/slides/slide10.xml", `<s xmlns:a="d"><a:p><a:r><a:t>last</a:t></a:r></a:p></s>`, "ppt/slides/slide2.xml", `<s xmlns:a="d"><a:p><a:r><a:t>second</a:t></a:r></a:p></s>`)
	for _, c := range []struct {
		name  string
		file  []byte
		plain bool
		text  []string
		note  string
	}{
		{"plain", []byte("a,b\n1,2\n"), true, nil, ""},
		{"utf-16", utf16, false, []string{"name;caf\u00e9"}, ""},
		{"old Windows letters", []byte("caf\xe9 5 \x80"), false, []string{"caf\u00e9 5 \u20ac"}, ""},
		{"word", word, false, []string{"Dear Ann,\n", "a \tb \t\n", "[comments]\ntoo long"}, ""},
		{"sheet", aSheet(), false, []string{"=== Sheet: Costs ===\n1:\tA=Rent\tB=1250.5\tAB=2026-01-01\n4:\tA=Power\tB=3\n", "=== Sheet: Old === (hidden)\n1:\tA=kept\n"}, ""},
		{"slides", slides, false, []string{"=== Slide 2 ===\nsecond\n\n=== Slide 10 ===\nlast"}, ""},
		{"opendocument", odt, false, []string{"One two\nthree\n"}, ""},
		{"broken picture", []byte("\x89PNG\r\n\x1a\n\x00\x00"), false, nil, "damaged"},
		{"a picture from a phone that keeps its own kind", []byte("\x00\x00\x00\x18ftypheic\x00\x00\x00\x00"), false, nil, "as a JPEG or PNG"},
		{"old Office", []byte("\xd0\xcf\x11\xe0\xa1\xb1\x1a\xe1\x00\x00"), false, nil, "old Office format"},
		{"locked Office", []byte("\xd0\xcf\x11\xe0\xa1\xb1\x1a\xe1E\x00n\x00c\x00r\x00y\x00p\x00t\x00e\x00d\x00P\x00a\x00c\x00k\x00a\x00g\x00e\x00"), false, nil, "locked with a password"},
		{"any archive", zipped("a.txt", "x"), false, nil, "not text, a PDF or an office document"},
		{"broken archive", []byte("PK\x03\x04rubbish"), false, nil, "damaged"},
		{"a program", []byte("\x7fELF\x00\x00\x01"), false, nil, "not text, a PDF or an office document"},
		{"broken XML", zipped("word/document.xml", `<a><b></a>`), false, nil, "damaged"},
	} {
		got := b.give(c.file)
		if got.Plain != c.plain || !strings.Contains(got.Note, c.note) || (c.note == "") != (got.Note == "") || c.text == nil && got.Text != "" {
			t.Errorf("%s: %+v", c.name, got)
		}
		for _, w := range c.text {
			if !strings.Contains(got.Text, w) {
				t.Errorf("%s: lacks %q in %q", c.name, w, got.Text)
			}
		}
		if strings.Contains(got.Text, "struck") {
			t.Errorf("%s: has what was struck out", c.name)
		}
	}
	if _, err := exec.LookPath("pdftotext"); err != nil {
		if got := b.give(aPDF("Invoice 77")); !strings.Contains(got.Note, "pdftotext") {
			t.Errorf("without its reader: %+v", got)
		}
		return
	}
	if got := b.give(aPDF("Invoice 77")); !strings.Contains(got.Text, "Invoice 77") || got.Note != "" {
		t.Errorf("PDF: %+v", got)
	}
	if got := b.give([]byte("%PDF-1.4\nrubbish")); got.Text != "" || got.Note == "" {
		t.Errorf("broken PDF: %+v", got)
	}
}

// drawn is a page with words on it, as a picture of 1700 dots across.
func drawn(t *testing.T, line string) image.Image {
	dir := t.TempDir()
	if err := os.WriteFile(dir+"/a.pdf", aPDF(line), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("pdftoppm", "-r", "200", "-singlefile", "-png", dir+"/a.pdf", dir+"/a").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	f, err := os.Open(dir + "/a.png")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	p, err := png.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func asJPEG(p image.Image) []byte {
	var b bytes.Buffer
	jpeg.Encode(&b, p, &jpeg.Options{Quality: 85})
	return b.Bytes()
}

// sideways is what a phone held upright stores: the picture on its side, and a note of it.
func sideways(p image.Image) []byte {
	b := p.Bounds()
	out := image.NewGray(image.Rect(0, 0, b.Dy(), b.Dx()))
	for y := range b.Dy() {
		for x := range b.Dx() {
			out.Set(y, b.Dx()-1-x, p.At(x, y))
		}
	}
	j := asJPEG(out)
	exif := "Exif\x00\x00MM\x00*\x00\x00\x00\x08\x00\x01\x01\x12\x00\x03\x00\x00\x00\x01\x00\x06\x00\x00\x00\x00\x00\x00"
	return append(append(append([]byte{}, j[:2]...), "\xff\xe1\x00"+string(rune(len(exif)+2))+exif...), j[2:]...)
}

// scanned is a PDF that holds pictures and no text, a page for each.
func scanned(pages ...[]byte) []byte {
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	var at []int
	obj := func(s string) { at = append(at, b.Len()); fmt.Fprintf(&b, "%d 0 obj%s endobj\n", len(at), s) }
	kids := ""
	for i := range pages {
		kids += fmt.Sprintf("%d 0 R ", 3+i*3)
	}
	obj("<</Type/Catalog/Pages 2 0 R>>")
	obj(fmt.Sprintf("<</Type/Pages/Kids[%s]/Count %d>>", kids, len(pages)))
	for i, p := range pages {
		c, _, _ := image.DecodeConfig(bytes.NewReader(p))
		draw := "q 612 0 0 792 0 0 cm /I Do Q"
		obj(fmt.Sprintf("<</Type/Page/Parent 2 0 R/MediaBox[0 0 612 792]/Contents %d 0 R/Resources<</XObject<</I %d 0 R>>>>>>", 4+i*3, 5+i*3))
		obj(fmt.Sprintf("<</Length %d>>stream\n%s\nendstream", len(draw), draw))
		obj(fmt.Sprintf("<</Type/XObject/Subtype/Image/Width %d/Height %d/ColorSpace/DeviceRGB/BitsPerComponent 8/Filter/DCTDecode/Length %d>>stream\n%s\nendstream", c.Width, c.Height, len(p), p))
	}
	x := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(at)+1)
	for _, n := range at {
		fmt.Fprintf(&b, "%010d 00000 n \n", n)
	}
	fmt.Fprintf(&b, "trailer<</Size %d/Root 1 0 R>>\nstartxref\n%d\n%%%%EOF\n", len(at)+1, x)
	return b.Bytes()
}

func TestWhatIsReadOfAPicture(t *testing.T) {
	for _, p := range []string{"tesseract", "pdftoppm", "pdftotext"} {
		if _, err := exec.LookPath(p); err != nil {
			t.Skip("needs " + p)
		}
	}
	b := newBench(t, nil)
	page := drawn(t, "Invoice 4471 comes to 418.60 euros")
	var asPNG bytes.Buffer
	png.Encode(&asPNG, page)
	for name, f := range map[string][]byte{"PNG": asPNG.Bytes(), "JPEG": asJPEG(page), "from a phone, on its side": sideways(page), "scan": scanned(asJPEG(page))} {
		if got := b.give(f); !strings.Contains(got.Text, "4471") || !strings.Contains(got.Text, "418.60") || !strings.Contains(got.Note, "can be wrong") {
			t.Errorf("%s: %+v", name, got)
		}
	}
	// It ends in time, and says that it did not see all.
	many := make([][]byte, maxLooks+2)
	for i := range many {
		many[i] = asJPEG(page)
	}
	start := time.Now()
	if got := b.give(scanned(many...)); !strings.Contains(got.Text, "4471") || !strings.Contains(got.Note, "only its first pages") || time.Since(start) > readTime {
		t.Errorf("a long scan, after %s: %q", time.Since(start), got.Note)
	}
	// A tiny file that says it is enormous.
	huge := bytes.Clone(asPNG.Bytes())
	copy(huge[16:24], "\x7f\xff\xff\xff\x7f\xff\xff\xff")
	binary.BigEndian.PutUint32(huge[29:33], crc32.ChecksumIEEE(huge[12:29]))
	if got := b.give(huge); got.Text != "" || got.Note == "" {
		t.Errorf("an enormous picture: %+v", got)
	}
	white := image.NewGray(image.Rect(0, 0, 400, 400))
	for i := range white.Pix {
		white.Pix[i] = 255
	}
	if got := b.give(asJPEG(white)); got.Text != "" || got.Note != "no text was found in it" {
		t.Errorf("an empty picture: %+v", got)
	}
}

func FuzzTurned(f *testing.F) {
	f.Add([]byte("Exif\x00\x00II*\x00\x08\x00\x00\x00\x01\x00"))
	f.Fuzz(func(t *testing.T, b []byte) {
		if n := turned(b); n < 1 || n > 8 {
			t.Fatal(n)
		}
	})
}

// A small file that unpacks to more than anybody can keep ends early, and harms nothing.
func TestAFileThatGrows(t *testing.T) {
	b := newBench(t, nil)
	big := `<w:document` + wordNS + `><w:p><w:r><w:t>` + strings.Repeat("0123456789abcdef", 6<<20/16) + `</w:t></w:r></w:p></w:document>`
	got := b.give(zipped("word/document.xml", big))
	if len(got.Text) > MaxGivenText || len(got.Text) < MaxGivenText/2 || !strings.Contains(got.Note, "only the first") {
		t.Errorf("%d bytes, %q", len(got.Text), got.Note)
	}
	// Endless markup without a word of text, and entities that would double each time.
	deep := zipped("word/document.xml", `<w:document`+wordNS+`>`+strings.Repeat(`<w:p>`, 1<<20))
	if got := b.give(deep); len(got.Text) > MaxGivenText {
		t.Errorf("%d bytes", len(got.Text))
	}
	bomb := zipped("word/document.xml", `<!DOCTYPE a [<!ENTITY x "xxxxxxxxxx"><!ENTITY y "&x;&x;&x;&x;">]><w:document`+wordNS+`><w:p><w:r><w:t>&y;</w:t></w:r></w:p></w:document>`)
	if got := b.give(bomb); got.Text != "" {
		t.Errorf("it follows entities: %+v", got)
	}
}

func TestAttachedFilesInACommand(t *testing.T) {
	b := newBench(t, nil)
	file := []byte("#!/bin/sh\necho ran\n")
	sheet := aSheet()
	b.give(file)
	text := b.give(sheet)
	with := func(cmd string, files ...core.Attached) Status {
		in := `{"command":` + fmt.Sprintf("%q", cmd) + `}`
		r := NewRequest("shell", core.ClassWork, nil, []byte(in))
		r.Task, r.Write, r.Given = "t_1", []string{"."}, files
		return b.send(r)
	}
	a := core.Attached{Name: "run.sh", Sum: sumOf(file), Plain: true}
	c := core.Attached{Name: "costs.xlsx", Sum: sumOf(sheet), Text: int64(len(text.Text))}
	if st := with("cat /given/run.sh; grep -c Rent /given/costs.xlsx.txt; ls /given; ls", a, c); st.ExitCode != 0 || !strings.Contains(st.Output, "echo ran") || !strings.Contains(st.Output, "costs.xlsx\ncosts.xlsx.txt\nrun.sh\n") {
		t.Fatalf("%+v", st)
	}
	for _, cmd := range []string{"/given/run.sh", "echo x >> /given/run.sh", "echo x > /given/new", "rm -f /given/run.sh", "mv /given/run.sh /given/x", "chmod 777 /given/run.sh", "umount /given/run.sh", "mount -o remount,exec /given/run.sh"} {
		if st := with(cmd, a); st.State == Done && st.ExitCode == 0 {
			t.Errorf("%s worked: %s", cmd, st.Output)
		}
	}
	if st := with("ls /given 2>&1; true"); strings.Contains(st.Output, "run.sh") {
		t.Errorf("a task without files sees some: %s", st.Output)
	}
	// Whoever may write the workspace may still not reach the store by a link.
	if st := with("cp /given/run.sh mine && echo more >> mine && cat mine", a); st.ExitCode != 0 {
		t.Errorf("a copy cannot be worked on: %+v", st)
	}
	if kept, _ := os.ReadFile(b.state + "/given/" + a.Sum); string(kept) != string(file) {
		t.Error("the file itself was changed")
	}
	for _, name := range []string{"../x", "a/b", "", ".hidden", "..", "a\nb"} {
		if st := with("true", core.Attached{Name: name, Sum: a.Sum, Plain: true}); st.Error == "" && st.ExitCode == 0 && st.State == Done {
			t.Errorf("a file was put at %q", name)
		}
	}
	for _, sum := range []string{"../../token", strings.Repeat("0", 64), ""} {
		if st := with("true", core.Attached{Name: "x", Sum: sum}); st.Error == "" && st.ExitCode == 0 && st.State == Done {
			t.Errorf("%q was found", sum)
		}
	}
	if _, err := b.c.Give(context.Background(), sumOf([]byte("other")), file); err == nil {
		t.Error("a file was taken under the hash of another")
	}
}
