package office

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"encoding/xml"
	"io"
	"strconv"
	"strings"
	"testing"
)

const sampleMD = `# Quarterly report

Sales grew **12%** with *steady* costs and ` + "`code`" + `.

## Numbers

| Item | Cost |
|---|---|
| Rent | 1250 |
| Power & light | 300 |

- first point
  - nested point
- second point

1. step one
2. step two

> a quoted line

` + "```" + `
fmt.Println("hi")
` + "```" + `

See [the site](https://example.com) for more.
`

func parts(t *testing.T, b []byte) map[string]string {
	t.Helper()
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, f := range z.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(r)
		r.Close()
		if err != nil {
			t.Fatal(err)
		}
		out[f.Name] = string(data)
		// Every XML part must be well-formed, or Word refuses the file.
		if strings.HasSuffix(f.Name, ".xml") || strings.HasSuffix(f.Name, ".rels") {
			d := xml.NewDecoder(bytes.NewReader(data))
			for {
				_, err := d.Token()
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Fatalf("%s is not well-formed XML: %v", f.Name, err)
				}
			}
		}
	}
	return out
}

func TestDOCX(t *testing.T) {
	b, err := DOCX("", sampleMD)
	if err != nil {
		t.Fatal(err)
	}
	p := parts(t, b)
	doc := p["word/document.xml"]
	for _, want := range []string{"Quarterly report", "Heading1", "Heading2", "<w:b/>", "<w:i/>",
		"Power &amp; light", "tblHeader", "https://example.com", "fmt.Println"} {
		if !strings.Contains(doc, want) {
			t.Errorf("document.xml lacks %q", want)
		}
	}
	if !strings.Contains(p["docProps/core.xml"], "Quarterly report") {
		t.Error("core title not taken from first heading")
	}
	if !strings.Contains(p["word/numbering.xml"], "startOverride") {
		t.Error("numbered list does not restart")
	}
}

func TestXLSX(t *testing.T) {
	b, err := XLSX("Costs", []Sheet{
		{Name: "Costs/Q1", Rows: [][]any{
			{"item", "cost", "paid"},
			{"rent", json.Number("1250.50"), true},
			{"power", 300.0, false},
			{"total", "=SUM(B2:B3)", nil},
		}},
		{Name: "Costs/Q1", Rows: [][]any{{"x"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	p := parts(t, b)
	if !strings.Contains(p["xl/workbook.xml"], `name="Costs-Q1"`) || !strings.Contains(p["xl/workbook.xml"], `name="Costs-Q1 2"`) {
		t.Errorf("sheet names not made legal/unique: %s", p["xl/workbook.xml"])
	}
	sheet := p["xl/worksheets/sheet1.xml"]
	for _, want := range []string{"<v>1250.50</v>", "<f>SUM(B2:B3)</f>", `t="b"`, "autoFilter", "frozen"} {
		if !strings.Contains(sheet, want) {
			t.Errorf("sheet1 lacks %q", want)
		}
	}
	if !strings.Contains(p["xl/sharedStrings.xml"], "rent") {
		t.Error("shared strings lack rent")
	}
	if _, err := XLSX("", nil); err == nil {
		t.Error("empty workbook accepted")
	}
}

func TestPPTX(t *testing.T) {
	b, err := PPTX("Deck", "# Opening\n\n- one\n- two\n\n# Second\n\nSome words.\n\n---\n\n- after a rule\n")
	if err != nil {
		t.Fatal(err)
	}
	p := parts(t, b)
	slides := 0
	for name := range p {
		if strings.HasPrefix(name, "ppt/slides/slide") {
			slides++
		}
	}
	if slides != 4 {
		t.Fatalf("slides = %d, want 4 (%v)", slides, p)
	}
	if !strings.Contains(p["ppt/slides/slide1.xml"], "Deck") || !strings.Contains(p["ppt/slides/slide2.xml"], "Opening") || !strings.Contains(p["ppt/slides/slide3.xml"], "Second") {
		t.Error("slide titles missing")
	}
}

func TestPDF(t *testing.T) {
	long := sampleMD + "\n\n" + strings.Repeat("A long paragraph that must wrap across the page width without running off the edge. ", 60)
	b, err := PDF("", long)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(b, []byte("%PDF-1.4")) || !bytes.Contains(b, []byte("%%EOF")) {
		t.Fatal("not a PDF")
	}
	// Every xref offset must point at its object, or readers repair
	// or refuse the file.
	s := string(b)
	xref := strings.LastIndex(s, "\nxref\n")
	lines := strings.Split(s[xref+1:], "\n")
	count, _ := strconv.Atoi(strings.Fields(lines[1])[1])
	for i := 1; i < count; i++ {
		off, _ := strconv.Atoi(strings.Fields(lines[2+i])[0])
		want := strconv.Itoa(i) + " 0 obj"
		if !strings.HasPrefix(s[off:], want) {
			t.Fatalf("xref %d points at %q, want %q", i, s[off:off+20], want)
		}
	}
	if !strings.Contains(s, "/Count ") {
		t.Error("no page count")
	}
	// Title with WinAnsi trouble is escaped, not raw.
	b, _ = PDF("Café — “quoted” (x)", "body")
	if bytes.Contains(b, []byte("“")) {
		t.Error("raw unicode in PDF")
	}
}

func TestParseAndRuns(t *testing.T) {
	blocks := Parse(sampleMD)
	kinds := map[string]int{}
	for _, b := range blocks {
		kinds[b.Kind]++
	}
	for _, k := range []string{"heading", "para", "table", "bullet", "number", "quote", "code"} {
		if kinds[k] == 0 {
			t.Errorf("no %s block in %v", k, kinds)
		}
	}
	runs := Runs("a **bold** and `code` and [x](https://e.example)")
	if len(runs) != 6 || !runs[1].Bold || !runs[3].Code || runs[5].Link == "" {
		t.Fatalf("runs = %+v", runs)
	}
	if got := Plain("**a** [b](https://e.example)"); got != "a b (https://e.example)" {
		t.Fatalf("Plain = %q", got)
	}
}
