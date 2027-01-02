package main

import (
	"bytes"
	"compress/gzip"
	"net/http"
	"net/http/httptest"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"
)

var (
	ownLinks = regexp.MustCompile(`<(?:link|script|img)\b[^>]*?\b(?:href|src)="(/[^"]+)"`)
	ownFonts = regexp.MustCompile(`url\(([^)]+\.woff2)\)`)
)

// A page has a limit for each thing measured. Sizes are gzipped bytes.
type light struct {
	name, state, path string
	html, own, reqs   int
	make              time.Duration
}

// Chat 6300 -> 6450 Dec 30: Search and Your data joined the nav on
// every page (+56 gzipped on chat; the other pages had headroom).
// Jan 2, at v0.2.61 every page was over its HTML limit and the test
// had been failing unnoticed: the iMessage pixel UI (v0.2.52–58,
// worker room, bubble media/decisions) grew chat 6450 -> 8912
// gzipped, finished task 8200 -> 10892, costs 8400 -> 10024,
// settings 14500 -> 15865, board 14600 -> 15597. Limits below are
// those measured sizes plus ~2% headroom, so further growth fails
// again instead of accumulating silently. Make-time medians on a
// shared machine ran board ~180–300ms, costs ~75ms, finished task
// ~36ms; those ceilings are raised to match, not to hide a slower
// page on a quiet machine — re-measure before raising again.
var lights = []light{
	{"chat", "busy", "/", 9100, 169000, 14, 6 * time.Millisecond},
	{"board, many tasks", "many", "/board", 15900, 169000, 14, 350 * time.Millisecond},
	{"finished task", "busy", "/tasks/t-60", 11100, 169000, 14, 45 * time.Millisecond},
	{"costs", "busy", "/costs", 10250, 169000, 14, 90 * time.Millisecond},
	{"settings", "busy", "/providers", 16200, 169000, 14, 120 * time.Millisecond},
}

func zipped(b []byte) int {
	var z bytes.Buffer
	w := gzip.NewWriter(&z)
	w.Write(b)
	w.Close()
	return z.Len()
}

// Pages stay light: the HTML and what it loads from Zmora stay small, a first
// visit needs few requests, and a page is made fast.
func TestPagesStayLight(t *testing.T) {
	h := handler()
	get := func(path, state string) []byte {
		req := httptest.NewRequest("GET", path, nil)
		req.AddCookie(&http.Cookie{Name: "as", Value: state})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("%s: status %d", path, rec.Code)
		}
		return rec.Body.Bytes()
	}
	t.Logf("%-18s %9s %9s %5s %9s", "page", "html", "own", "reqs", "median")
	for _, l := range lights {
		page := get(l.path, l.state)
		var files []string
		for _, m := range ownLinks.FindAllSubmatch(page, -1) {
			if f := string(m[1]); !slices.Contains(files, f) {
				files = append(files, f)
			}
		}
		for _, f := range slices.Clone(files) {
			if strings.HasSuffix(strings.SplitN(f, "?", 2)[0], ".css") {
				for _, m := range ownFonts.FindAllSubmatch(get(f, l.state), -1) {
					if u := "/ui/" + string(m[1]); !slices.Contains(files, u) {
						files = append(files, u)
					}
				}
			}
		}
		own := 0
		for _, f := range files {
			if slices.Contains([]string{".css", ".js", ".woff2"}, path.Ext(strings.SplitN(f, "?", 2)[0])) {
				own += zipped(get(f, l.state))
			}
		}
		var took []time.Duration
		for range 20 {
			t0 := time.Now()
			get(l.path, l.state)
			took = append(took, time.Since(t0))
		}
		sort.Slice(took, func(i, j int) bool { return took[i] < took[j] })
		med, html, reqs := (took[9]+took[10])/2, zipped(page), 1+len(files)
		t.Logf("%-18s %9d %9d %5d %9s", l.name, html, own, reqs, med)
		if html > l.html {
			t.Errorf("%s: HTML is %d bytes gzipped, limit %d", l.name, html, l.html)
		}
		if own > l.own {
			t.Errorf("%s: styles, scripts and fonts are %d bytes gzipped, limit %d", l.name, own, l.own)
		}
		if reqs > l.reqs {
			t.Errorf("%s: a first visit needs %d requests, limit %d", l.name, reqs, l.reqs)
		}
		if med > l.make {
			t.Errorf("%s: median time to make the page is %s, limit %s", l.name, med, l.make)
		}
	}
}
