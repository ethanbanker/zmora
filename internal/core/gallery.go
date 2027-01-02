package core

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// Gallery passthrough (Jan 1 2027 live dog test, v0.2.60): a producer,
// reviewer and third slice took 3m31 and seven judge calls, largely
// because models recopied long gallery rows and the judge then failed
// exact-copy slips in addresses. Gallery rows are harness data, not
// prose: a model selects by placeholder and the harness inserts the
// exact rows image_search returned (or a child returned), applying
// keep/drop and backfilling from surplus candidates in source order.
//
//	[[gallery]]                         all source rows
//	[[gallery:count=8]]                 first 8
//	[[gallery:drop=2,5;count=8]]        drop, then backfill to 8
//	[[gallery:keep=1,3,4;count=8]]      keeps first, then backfill
//
// Indices are 1-based source-row numbers. A summary that already
// carries a gallery is canonicalised row by row against the source,
// so a recopied address parameter cannot fail an otherwise good
// result. A reviewer/checker briefed to return keep/drop marks is not
// a gallery producer: no gallery block or gallery artifact is demanded
// of it, and the default judge does not judge the checker (the
// producer is judged and the orchestrator merges).

var (
	galleryBlockRE       = regexp.MustCompile("(?s)```gallery\\n(.*?)\\n```")
	galleryPlaceholderRE = regexp.MustCompile(`\[\[gallery(?::([^\]]*))?\]\]`)
	checkerRE            = regexp.MustCompile(`(?i)\b(review(er|ing)?|independent(ly)? (check|review|verify)|checker|check of)\b`)
	keepDropRE           = regexp.MustCompile(`(?i)\bkeep\b.{0,80}\bdrop\b|\bdrop\b.{0,80}\bkeep\b|keep/drop|keep or drop`)
	galleryAskRE         = regexp.MustCompile(`(?i)\b(gallery block|photo gallery|pictures?|photos?|images?)\b`)
)

// CheckerReport: a reviewer/checker whose return shape is keep/drop
// marks (or an equivalent verdict report), not the artifact itself.
func CheckerReport(sp Spec) bool {
	text := sp.Goal + "\n" + sp.Brief + "\n" + sp.Verification
	return checkerRE.MatchString(text) && keepDropRE.MatchString(text) &&
		(sp.Output == "" || sp.Output == ReadOnly)
}

type gallerySource struct {
	title string
	rows  []string
}

// parseGallery extracts title and rows from the first gallery block.
func parseGallery(text string) (gallerySource, bool) {
	m := galleryBlockRE.FindStringSubmatch(text)
	if m == nil {
		return gallerySource{}, false
	}
	lines := strings.Split(strings.TrimSpace(m[1]), "\n")
	if len(lines) < 2 {
		return gallerySource{}, false
	}
	var rows []string
	for _, line := range lines[1:] {
		if strings.TrimSpace(line) != "" {
			rows = append(rows, strings.TrimSpace(line))
		}
	}
	if len(rows) == 0 {
		return gallerySource{}, false
	}
	return gallerySource{title: strings.TrimSpace(lines[0]), rows: rows}, true
}

// galleryRowsOf is the newest gallery this task can present without a
// model recopying it: its own latest image_search result, else the
// latest child result carrying a gallery.
func galleryRowsOf(t Task) (gallerySource, bool) {
	for i := len(t.Steps) - 1; i >= 0; i-- {
		for _, c := range t.Steps[i].Calls() {
			if c != nil && c.Tool == "image_search" && c.Result != nil && c.Result.State == "done" {
				if g, ok := parseGallery(c.Result.Output); ok {
					return g, true
				}
			}
		}
	}
	for i := len(t.Steps) - 1; i >= 0; i-- {
		for j := len(t.Steps[i].Returned) - 1; j >= 0; j-- {
			if g, ok := parseGallery(t.Steps[i].Returned[j].Summary); ok {
				return g, true
			}
		}
	}
	return gallerySource{}, false
}

func galleryTitle(title string, n int) string {
	name, _, _ := strings.Cut(title, "|")
	name = strings.TrimSpace(name)
	if name == "" {
		name = "pictures"
	}
	return fmt.Sprintf("%s | %d pictures", name, n)
}

func renderGallery(g gallerySource, rows []string) string {
	return "```gallery\n" + galleryTitle(g.title, len(rows)) + "\n" +
		strings.Join(rows, "\n") + "\n```"
}

func selectGalleryRows(g gallerySource, spec string) []string {
	keep := map[int]bool{}
	drop := map[int]bool{}
	count := 0
	hasKeep := false
	for _, part := range strings.Split(spec, ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "count":
			count = atoiGallery(strings.TrimSpace(v))
		case "keep", "drop":
			for _, s := range strings.Split(v, ",") {
				if n := atoiGallery(strings.TrimSpace(s)); n >= 1 && n <= len(g.rows) {
					if k == "keep" {
						keep[n], hasKeep = true, true
					} else {
						drop[n] = true
					}
				}
			}
		}
	}
	var rows []string
	used := map[int]bool{}
	add := func(i int) {
		if !used[i] && !drop[i] && (count <= 0 || len(rows) < count) {
			rows = append(rows, g.rows[i-1])
			used[i] = true
		}
	}
	if hasKeep {
		for i := 1; i <= len(g.rows); i++ {
			if keep[i] {
				add(i)
			}
		}
	}
	// Backfill from surplus candidates in source order: merging a
	// reviewer drop never needs a fresh search while rows remain.
	for i := 1; i <= len(g.rows); i++ {
		add(i)
	}
	return rows
}

// rowKey identifies a gallery row by title, else by thumb/full host+path
// (query parameters are exactly what recopying corrupts).
func rowKeys(row string) []string {
	parts := strings.Split(row, "|")
	var keys []string
	if len(parts) > 0 && strings.TrimSpace(parts[0]) != "" {
		keys = append(keys, "t:"+strings.ToLower(strings.TrimSpace(parts[0])))
	}
	for _, p := range parts[1:min(len(parts), 3)] {
		u := strings.TrimSpace(p)
		if i := strings.Index(u, "?"); i > 0 {
			u = u[:i]
		}
		if u != "" {
			keys = append(keys, "u:"+strings.ToLower(u))
		}
	}
	return keys
}

// canonicalGallery rewrites a recopied gallery with exact source rows.
func canonicalGallery(summary string, g gallerySource) string {
	byKey := map[string]string{}
	for _, row := range g.rows {
		for _, k := range rowKeys(row) {
			if _, ok := byKey[k]; !ok {
				byKey[k] = row
			}
		}
	}
	return galleryBlockRE.ReplaceAllStringFunc(summary, func(block string) string {
		got, ok := parseGallery(block)
		if !ok {
			return block
		}
		var rows []string
		seen := map[string]bool{}
		for _, row := range got.rows {
			exact := row
			for _, k := range rowKeys(row) {
				if src, ok := byKey[k]; ok {
					exact = src
					break
				}
			}
			if !seen[exact] {
				rows = append(rows, exact)
				seen[exact] = true
			}
		}
		return renderGallery(g, rows)
	})
}

// PresentedAction is a completion as the harness presents it: gallery
// placeholders expanded from source rows, recopied galleries
// canonicalised, a stray "gallery" artifact token dropped (a gallery
// is not a file), and image_search evidence supplied by the harness
// when the model left it out. Checker keep/drop reports pass through
// untouched.
func PresentedAction(t Task, a Action) Action {
	out := a
	if len(out.Artifacts) > 0 {
		arts := make([]string, 0, len(out.Artifacts))
		for _, p := range out.Artifacts {
			switch strings.ToLower(strings.TrimSpace(p)) {
			case "gallery", "gallery block", "```gallery":
				// not a file; the gallery rides in the summary
			default:
				arts = append(arts, p)
			}
		}
		out.Artifacts = arts
	}
	g, ok := galleryRowsOf(t)
	if !ok || CheckerReport(t.Spec) {
		return out
	}
	if galleryPlaceholderRE.MatchString(out.Summary) {
		out.Summary = galleryPlaceholderRE.ReplaceAllStringFunc(out.Summary, func(ph string) string {
			m := galleryPlaceholderRE.FindStringSubmatch(ph)
			return renderGallery(g, selectGalleryRows(g, m[1]))
		})
	} else if strings.Contains(out.Summary, "```gallery") {
		out.Summary = canonicalGallery(out.Summary, g)
	} else if galleryAskRE.MatchString(t.Spec.Goal + "\n" + t.Spec.Brief + "\n" + t.Spec.Verification) {
		// A producer that completed in prose still presents the exact
		// rows; the model never has to recopy them to be believed.
		out.Summary = strings.TrimSpace(out.Summary) + "\n\n" + renderGallery(g, g.rows)
	}
	if emptyJSON(out.Evidence) {
		out.Evidence, _ = json.Marshal(map[string]string{
			"tool":   "image_search",
			"result": fmt.Sprintf("%d load-verified pictures; gallery rows inserted by the harness", len(g.rows)),
		})
	}
	return out
}

// JudgeRounds counts finished judge verdicts in this attempt.
func JudgeRounds(t Task) int {
	n := 0
	for k, a := range t.Asides {
		if a.Done && strings.HasPrefix(k, "judge/") {
			n++
		}
	}
	return n
}

// MaxJudgeRounds caps judge loops per slice: one fail to fix, one
// re-check. A third completion blocks to the parent/orchestrator to
// merge or escalate instead of burning another judge round.
const MaxJudgeRounds = 2

func atoiGallery(s string) int {
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0
		}
		n = n*10 + int(r-'0')
	}
	return n
}
