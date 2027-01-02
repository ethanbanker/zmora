// Package office makes the deliverables people ask an agent for — a
// Word document, a spreadsheet, slides, a PDF — inside the single
// binary, with no key, no account and no program installed on the
// machine. Everything is the standard library: the Office formats are
// zip files of XML, and the PDF writer uses the core Helvetica family
// every reader carries.
//
// The input is the markdown a model already writes: headings,
// paragraphs, bullet and numbered lists, quotes, code blocks, tables,
// **bold**, *italic* and `code`. It is a deliverable subset, not a
// markdown engine: anything it does not know stands as plain text, so
// nothing a model wrote is silently dropped.
package office

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"regexp"
	"strings"
)

// Block is one piece of a document.
type Block struct {
	Kind  string // heading, para, bullet, number, quote, code, rule, table
	Level int    // heading level 1-6, list nesting 0-2
	Text  string // inline markdown, except code and table
	Rows  [][]string
}

var (
	headingRE = regexp.MustCompile(`^(#{1,6})\s+(.*)$`)
	bulletRE  = regexp.MustCompile(`^(\s*)[-*+]\s+(.*)$`)
	numberRE  = regexp.MustCompile(`^(\s*)\d+[.)]\s+(.*)$`)
	ruleRE    = regexp.MustCompile(`^\s*(-{3,}|\*{3,}|_{3,})\s*$`)
	tableSep  = regexp.MustCompile(`^\|?[\s:|-]+\|?$`)
)

// Parse splits markdown into blocks. Blank lines separate; a paragraph
// may run over several lines and is joined with spaces, as markdown
// reads it.
func Parse(md string) []Block {
	var out []Block
	lines := strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n")
	flush := func(para *[]string) {
		if len(*para) > 0 {
			out = append(out, Block{Kind: "para", Text: strings.Join(*para, " ")})
			*para = nil
		}
	}
	var para []string
	for i := 0; i < len(lines); i++ {
		line := strings.TrimRight(lines[i], " \t")
		trim := strings.TrimSpace(line)
		switch {
		case trim == "":
			flush(&para)
		case strings.HasPrefix(trim, "```"):
			flush(&para)
			var code []string
			for i++; i < len(lines) && !strings.HasPrefix(strings.TrimSpace(lines[i]), "```"); i++ {
				code = append(code, lines[i])
			}
			out = append(out, Block{Kind: "code", Text: strings.Join(code, "\n")})
		case headingRE.MatchString(trim):
			flush(&para)
			m := headingRE.FindStringSubmatch(trim)
			out = append(out, Block{Kind: "heading", Level: len(m[1]), Text: strings.TrimSpace(m[2])})
		case ruleRE.MatchString(line):
			flush(&para)
			out = append(out, Block{Kind: "rule"})
		case strings.HasPrefix(trim, "|") && i+1 < len(lines) && tableSep.MatchString(strings.TrimSpace(lines[i+1])) && strings.Contains(lines[i+1], "-"):
			flush(&para)
			var rows [][]string
			for ; i < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[i]), "|"); i++ {
				if tableSep.MatchString(strings.TrimSpace(lines[i])) && strings.Contains(lines[i], "-") && len(rows) > 0 {
					continue
				}
				rows = append(rows, splitRow(lines[i]))
			}
			i--
			out = append(out, Block{Kind: "table", Rows: rows})
		case bulletRE.MatchString(line):
			flush(&para)
			m := bulletRE.FindStringSubmatch(line)
			out = append(out, Block{Kind: "bullet", Level: min(len(m[1])/2, 2), Text: strings.TrimSpace(m[2])})
		case numberRE.MatchString(line):
			flush(&para)
			m := numberRE.FindStringSubmatch(line)
			out = append(out, Block{Kind: "number", Level: min(len(m[1])/2, 2), Text: strings.TrimSpace(m[2])})
		case strings.HasPrefix(trim, ">"):
			flush(&para)
			out = append(out, Block{Kind: "quote", Text: strings.TrimSpace(strings.TrimPrefix(trim, ">"))})
		default:
			para = append(para, trim)
		}
	}
	flush(&para)
	return out
}

func splitRow(line string) []string {
	line = strings.TrimSpace(line)
	line = strings.TrimPrefix(line, "|")
	line = strings.TrimSuffix(line, "|")
	parts := strings.Split(line, "|")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return parts
}

// Run is a stretch of inline text with one style.
type Run struct {
	Text         string
	Bold, Italic bool
	Code         bool
	Link         string
}

var inlineRE = regexp.MustCompile("`([^`]+)`|\\*\\*([^*]+)\\*\\*|__([^_]+)__|\\*([^*]+)\\*|_([^_]+)_|\\[([^\\]]+)\\]\\(([^)]+)\\)")

// Runs splits inline markdown into styled runs. Unmatched marks stand
// as written.
func Runs(s string) []Run {
	var out []Run
	for len(s) > 0 {
		m := inlineRE.FindStringSubmatchIndex(s)
		if m == nil {
			out = append(out, Run{Text: s})
			break
		}
		if m[0] > 0 {
			out = append(out, Run{Text: s[:m[0]]})
		}
		sub := func(i int) string {
			if m[2*i] < 0 {
				return ""
			}
			return s[m[2*i]:m[2*i+1]]
		}
		switch {
		case sub(1) != "":
			out = append(out, Run{Text: sub(1), Code: true})
		case sub(2) != "" || sub(3) != "":
			out = append(out, Run{Text: sub(2) + sub(3), Bold: true})
		case sub(4) != "" || sub(5) != "":
			out = append(out, Run{Text: sub(4) + sub(5), Italic: true})
		default:
			out = append(out, Run{Text: sub(6), Link: sub(7)})
		}
		s = s[m[1]:]
	}
	if len(out) == 0 {
		out = append(out, Run{Text: ""})
	}
	return out
}

// Plain is the text with inline marks read away, for places that
// cannot style (a slide title's plain form, a PDF table cell).
func Plain(s string) string {
	var b strings.Builder
	for _, r := range Runs(s) {
		b.WriteString(r.Text)
		if r.Link != "" && r.Link != r.Text {
			b.WriteString(" (" + r.Link + ")")
		}
	}
	return b.String()
}

// zipOf packs named parts into one Office file. Parts keep the order
// given; [Content_Types].xml comes first where a format wants it.
func zipOf(parts [][2]string) ([]byte, error) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, p := range parts {
		w, err := zw.Create(p[0])
		if err != nil {
			return nil, err
		}
		if _, err := w.Write([]byte(p[1])); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func esc(s string) string {
	var b strings.Builder
	xml.EscapeText(&b, []byte(s))
	return b.String()
}

// TitleOf is a document's title: the one given, else its first
// heading, else empty.
func TitleOf(title string, blocks []Block) string {
	if strings.TrimSpace(title) != "" {
		return strings.TrimSpace(title)
	}
	for _, b := range blocks {
		if b.Kind == "heading" {
			return Plain(b.Text)
		}
	}
	return ""
}
