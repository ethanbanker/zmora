package office

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Sheet is one spreadsheet tab. A cell is a string, a number, a bool
// or nil for empty; a string starting with "=" is a formula, as in
// Excel itself. JSON numbers arrive as json.Number and stay exact.
type Sheet struct {
	Name string
	Rows [][]any
}

// XLSX makes an Excel workbook: header row bold and frozen, filters
// on, column widths fitted to what stands in them.
func XLSX(title string, sheets []Sheet) ([]byte, error) {
	if len(sheets) == 0 {
		return nil, fmt.Errorf("a spreadsheet needs at least one sheet of rows")
	}
	shared := map[string]int{}
	var strings_ []string
	share := func(s string) int {
		if i, ok := shared[s]; ok {
			return i
		}
		shared[s] = len(strings_)
		strings_ = append(strings_, s)
		return len(strings_) - 1
	}
	parts := [][2]string{}
	var contentTypes, workbook, workbookRels strings.Builder
	contentTypes.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/><Override PartName="/xl/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"/><Override PartName="/xl/sharedStrings.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sharedStrings+xml"/><Override PartName="/docProps/core.xml" ContentType="application/vnd.openxmlformats-package.core-properties+xml"/>`)
	workbook.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?><workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets>`)
	workbookRels.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`)
	used := map[string]bool{}
	var sheetParts [][2]string
	for i, sh := range sheets {
		name := sheetName(sh.Name, i, used)
		fmt.Fprintf(&contentTypes, `<Override PartName="/xl/worksheets/sheet%d.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>`, i+1)
		fmt.Fprintf(&workbook, `<sheet name="%s" sheetId="%d" r:id="rId%d"/>`, esc(name), i+1, i+1)
		fmt.Fprintf(&workbookRels, `<Relationship Id="rId%d" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet%d.xml"/>`, i+1, i+1)
		sheetParts = append(sheetParts, [2]string{fmt.Sprintf("xl/worksheets/sheet%d.xml", i+1), sheetXML(sh, share)})
	}
	contentTypes.WriteString(`</Types>`)
	workbook.WriteString(`</sheets></workbook>`)
	fmt.Fprintf(&workbookRels, `<Relationship Id="rId%d" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/><Relationship Id="rId%d" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/sharedStrings" Target="sharedStrings.xml"/></Relationships>`, len(sheets)+1, len(sheets)+2)
	var ss strings.Builder
	fmt.Fprintf(&ss, `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><sst xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" count="%d" uniqueCount="%d">`, len(strings_), len(strings_))
	for _, s := range strings_ {
		ss.WriteString(`<si><t xml:space="preserve">` + esc(s) + `</t></si>`)
	}
	ss.WriteString(`</sst>`)
	parts = append(parts,
		[2]string{"[Content_Types].xml", contentTypes.String()},
		[2]string{"_rels/.rels", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/><Relationship Id="rId2" Type="http://schemas.openxmlformats.org/package/2006/relationships/metadata/core-properties" Target="docProps/core.xml"/></Relationships>`},
		[2]string{"xl/workbook.xml", workbook.String()},
		[2]string{"xl/_rels/workbook.xml.rels", workbookRels.String()},
		[2]string{"xl/styles.xml", xlsxStyles},
		[2]string{"xl/sharedStrings.xml", ss.String()},
	)
	parts = append(parts, sheetParts...)
	parts = append(parts, [2]string{"docProps/core.xml", coreProps(title)})
	return zipOf(parts)
}

// sheetName keeps Excel's rules: at most 31 characters, none of
// []:*?/\, and no two alike.
func sheetName(name string, i int, used map[string]bool) string {
	name = strings.Map(func(r rune) rune {
		if strings.ContainsRune(`[]:*?/\`, r) {
			return '-'
		}
		return r
	}, strings.TrimSpace(name))
	if r := []rune(name); len(r) > 31 {
		name = string(r[:31])
	}
	if name == "" {
		name = fmt.Sprintf("Sheet%d", i+1)
	}
	base := name
	for n := 2; used[strings.ToLower(name)]; n++ {
		name = fmt.Sprintf("%s %d", base, n)
		if r := []rune(name); len(r) > 31 {
			name = string(r[:31])
		}
	}
	used[strings.ToLower(name)] = true
	return name
}

func sheetXML(sh Sheet, share func(string) int) string {
	cols := 0
	width := []float64{}
	for _, row := range sh.Rows {
		cols = max(cols, len(row))
		for c, cell := range row {
			for c >= len(width) {
				width = append(width, 0)
			}
			width[c] = max(width[c], float64(len([]rune(cellText(cell)))))
		}
	}
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?><worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">`)
	if len(sh.Rows) > 1 && cols > 0 {
		fmt.Fprintf(&b, `<sheetViews><sheetView workbookViewId="0"><pane ySplit="1" topLeftCell="A2" activePane="bottomLeft" state="frozen"/><selection pane="bottomLeft" activeCell="A2" sqref="A2"/></sheetView></sheetViews>`)
	}
	if cols > 0 {
		b.WriteString("<cols>")
		for c := 0; c < cols; c++ {
			w := min(max(width[c]+2, 10), 60)
			fmt.Fprintf(&b, `<col min="%d" max="%d" width="%.0f" customWidth="1"/>`, c+1, c+1, w)
		}
		b.WriteString("</cols>")
	}
	b.WriteString("<sheetData>")
	for r, row := range sh.Rows {
		fmt.Fprintf(&b, `<row r="%d">`, r+1)
		for c, cell := range row {
			ref := colLetters(c) + strconv.Itoa(r+1)
			style := ""
			if r == 0 {
				style = ` s="1"`
			}
			switch v := cell.(type) {
			case nil:
			case bool:
				n := 0
				if v {
					n = 1
				}
				fmt.Fprintf(&b, `<c r="%s"%s t="b"><v>%d</v></c>`, ref, style, n)
			case json.Number:
				if _, err := v.Float64(); err == nil {
					fmt.Fprintf(&b, `<c r="%s"%s><v>%s</v></c>`, ref, style, v.String())
				} else {
					fmt.Fprintf(&b, `<c r="%s"%s t="s"><v>%d</v></c>`, ref, style, share(v.String()))
				}
			case float64:
				if math.IsNaN(v) || math.IsInf(v, 0) {
					fmt.Fprintf(&b, `<c r="%s"%s t="s"><v>%d</v></c>`, ref, style, share(strconv.FormatFloat(v, 'g', -1, 64)))
				} else {
					fmt.Fprintf(&b, `<c r="%s"%s><v>%s</v></c>`, ref, style, strconv.FormatFloat(v, 'g', -1, 64))
				}
			case string:
				if strings.HasPrefix(v, "=") && len(v) > 1 && r > 0 {
					fmt.Fprintf(&b, `<c r="%s"%s><f>%s</f></c>`, ref, style, esc(strings.TrimPrefix(v, "=")))
				} else if v != "" {
					fmt.Fprintf(&b, `<c r="%s"%s t="s"><v>%d</v></c>`, ref, style, share(v))
				}
			default:
				fmt.Fprintf(&b, `<c r="%s"%s t="s"><v>%d</v></c>`, ref, style, share(fmt.Sprint(v)))
			}
		}
		b.WriteString("</row>")
	}
	b.WriteString("</sheetData>")
	if len(sh.Rows) > 1 && cols > 0 {
		fmt.Fprintf(&b, `<autoFilter ref="A1:%s%d"/>`, colLetters(cols-1), len(sh.Rows))
	}
	b.WriteString("</worksheet>")
	return b.String()
}

func cellText(cell any) string {
	switch v := cell.(type) {
	case nil:
		return ""
	case string:
		return v
	default:
		return fmt.Sprint(v)
	}
}

func colLetters(c int) string {
	s := ""
	for c >= 0 {
		s = string(rune('A'+c%26)) + s
		c = c/26 - 1
	}
	return s
}

const xlsxStyles = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">
<fonts count="2"><font><sz val="11"/><name val="Calibri"/></font><font><b/><sz val="11"/><name val="Calibri"/></font></fonts>
<fills count="3"><fill><patternFill patternType="none"/></fill><fill><patternFill patternType="gray125"/></fill><fill><patternFill patternType="solid"><fgColor rgb="FFE8E8E8"/></patternFill></fill></fills>
<borders count="1"><border/></borders>
<cellStyleXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0"/></cellStyleXfs>
<cellXfs count="2"><xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0"/><xf numFmtId="0" fontId="1" fillId="2" borderId="0" xfId="0" applyFont="1" applyFill="1"/></cellXfs>
</styleSheet>`
