package daemon

// image_search: pictures to show in chat, Muse-style. Sources are public
// APIs and indexes that need no key and no Google scraping: DuckDuckGo
// images, Openverse (openly licensed, attributed) and Wikimedia Commons.
// Any source may throttle or be down; the others still answer, and the
// result says which sources contributed. The tool returns a gallery block
// the model copies into its reply; prose.go draws it as a grid.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"zmora/internal/core"
)

type imageResult struct {
	Title, Thumb, Full, Source, Credit string
}

const apiUA = "Zmora/0.2 (https://github.com/ethanbanker/zmora; image search)"

const imageUA = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0 Safari/537.36"

// imageFetch is previewFetch with a browser-ish face for the indexes that
// challenge obvious bots; same SSRF-safe dialer, caps and redirect rules.
func imageFetch(ctx context.Context, raw string, max int64) ([]byte, error) {
	return imageFetchUA(ctx, raw, max, imageUA)
}

func imageFetchUA(ctx context.Context, raw string, max int64, ua string) ([]byte, error) {
	u, err := url.Parse(raw)
	if err != nil || !previewPublic(u) {
		return nil, errors.New("image search: not a public address")
	}
	req, err := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Accept", "application/json,text/html,*/*")
	req.Header.Set("Referer", "https://duckduckgo.com/")
	resp, err := previewClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("image search: %s", resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil || int64(len(b)) > max {
		return nil, errors.New("image search: too large")
	}
	return b, nil
}

var vqdRe = regexp.MustCompile(`vqd=([0-9]+-[0-9]+)`)

func ddgImages(ctx context.Context, query, safe string, count int) ([]imageResult, error) {
	kp := map[string]string{"strict": "1", "moderate": "-1", "off": "-2"}[safe]
	page, err := imageFetch(ctx, "https://duckduckgo.com/?q="+url.QueryEscape(query)+"&iax=images&ia=images&kp="+kp, 512<<10)
	if err != nil {
		return nil, err
	}
	m := vqdRe.FindSubmatch(page)
	if m == nil {
		return nil, errors.New("duckduckgo gave no image token")
	}
	p := "1"
	if safe == "off" {
		p = "-1"
	}
	raw := "https://duckduckgo.com/i.js?l=us-en&o=json&q=" + url.QueryEscape(query) +
		"&vqd=" + string(m[1]) + "&f=,,,&p=" + p
	body, err := imageFetchUA(ctx, raw, 2<<20, apiUA)
	if err != nil {
		return nil, err
	}
	var got struct {
		Results []struct {
			Title, Image, Thumbnail, URL, Source string
		}
	}
	if json.Unmarshal(body, &got) != nil || len(got.Results) == 0 {
		return nil, errors.New("duckduckgo images unavailable (challenged or empty)")
	}
	var out []imageResult
	for _, r := range got.Results {
		if len(out) >= count {
			break
		}
		out = append(out, imageResult{Title: r.Title, Thumb: r.Thumbnail, Full: r.Image,
			Source: r.URL, Credit: r.Source})
	}
	return out, nil
}

func openverseImages(ctx context.Context, query, safe string, count int) ([]imageResult, error) {
	mature := "false"
	if safe == "off" {
		mature = "true"
	}
	raw := "https://api.openverse.org/v1/images/?q=" + url.QueryEscape(query) +
		fmt.Sprintf("&page_size=%d&filter_dead=false&mature=%s", count, mature)
	body, err := imageFetchUA(ctx, raw, 2<<20, apiUA)
	if err != nil {
		return nil, err
	}
	var got struct {
		Results []struct {
			Title             string
			URL               string
			ForeignLandingURL string `json:"foreign_landing_url"`
			Creator           string
			License           string
			LicenseVersion    string `json:"license_version"`
			Thumbnail         string
			Provider          string
			Mature            bool
		}
	}
	if json.Unmarshal(body, &got) != nil || len(got.Results) == 0 {
		return nil, errors.New("openverse unavailable (throttled or empty)")
	}
	var out []imageResult
	for _, r := range got.Results {
		if safe != "off" && r.Mature {
			continue
		}
		credit := strings.TrimSpace(r.Creator + " · " + strings.ToUpper(r.License) + " " + r.LicenseVersion + " via Openverse")
		thumb := r.Thumbnail
		if thumb == "" {
			thumb = r.URL
		}
		out = append(out, imageResult{Title: r.Title, Thumb: thumb, Full: r.URL,
			Source: r.ForeignLandingURL, Credit: credit})
	}
	return out, nil
}

var tagStrip = regexp.MustCompile(`<[^>]*>`)

func wikimediaImages(ctx context.Context, query string, count int) ([]imageResult, error) {
	// list=search then imageinfo by title: generator=search answers
	// "cirrussearch too busy" under load far more often.
	raw := "https://commons.wikimedia.org/w/api.php?action=query&list=search&srnamespace=6" +
		"&srlimit=" + fmt.Sprint(count*2) + "&srsearch=" + url.QueryEscape(query) + "&format=json"
	body, err := imageFetchUA(ctx, raw, 1<<20, apiUA)
	if err != nil {
		return nil, err
	}
	var found struct {
		Query struct {
			Search []struct{ Title string }
		}
	}
	if json.Unmarshal(body, &found) != nil || len(found.Query.Search) == 0 {
		return nil, fmt.Errorf("wikimedia commons unavailable: %s", clip(string(body), 140))
	}
	var titles []string
	for _, r := range found.Query.Search {
		titles = append(titles, r.Title)
	}
	raw = "https://commons.wikimedia.org/w/api.php?action=query&prop=imageinfo" +
		"&iiprop=url%7Cmime%7Cextmetadata&iiurlwidth=640&format=json&titles=" +
		url.QueryEscape(strings.Join(titles, "|"))
	body, err = imageFetchUA(ctx, raw, 2<<20, apiUA)
	if err != nil {
		return nil, err
	}
	var got struct {
		Query struct {
			Pages map[string]struct {
				Title string
				Info  []struct {
					URL, ThumbURL, DescriptionURL, Mime string
					ExtMetadata                         map[string]struct{ Value any }
				} `json:"imageinfo"`
			}
		}
	}
	if json.Unmarshal(body, &got) != nil {
		return nil, errors.New("wikimedia commons unavailable (busy or empty)")
	}
	byTitle := map[string]imageResult{}
	for _, pg := range got.Query.Pages {
		if len(pg.Info) == 0 {
			continue
		}
		info := pg.Info[0]
		switch info.Mime {
		case "image/jpeg", "image/png", "image/gif", "image/webp":
		default:
			continue
		}
		meta := func(k string) string {
			v, _ := info.ExtMetadata[k].Value.(string)
			return strings.TrimSpace(html.UnescapeString(tagStrip.ReplaceAllString(v, "")))
		}
		credit := strings.TrimSpace(meta("Artist") + " · " + meta("LicenseShortName") + " via Wikimedia Commons")
		title := strings.TrimPrefix(pg.Title, "File:")
		if i := strings.LastIndex(title, "."); i > 0 {
			title = title[:i]
		}
		thumb := info.ThumbURL
		if thumb == "" {
			thumb = info.URL
		}
		strip := func(u string) string { q, _, _ := strings.Cut(u, "?utm_"); return q }
		byTitle[pg.Title] = imageResult{Title: strings.ReplaceAll(title, "_", " "),
			Thumb: strip(thumb), Full: strip(info.URL), Source: info.DescriptionURL, Credit: credit}
	}
	var out []imageResult
	for _, title := range titles {
		if r, ok := byTitle[title]; ok && len(out) < count {
			out = append(out, r)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("wikimedia commons found no usable pictures")
	}
	return out, nil
}

// safeDefault: moderate normally; off when the person locked the chat to a
// model of their choosing (their unrestricted choice, e.g. a local Heretic
// lock) or kept work local-only. An explicit safe from the model — which
// reflects what the person asked — is honoured and reported.
func imageSafe(t core.Task, asked string) string {
	switch strings.ToLower(strings.TrimSpace(asked)) {
	case "strict", "moderate", "off":
		return strings.ToLower(strings.TrimSpace(asked))
	}
	if t.Spec.Locked() || t.Spec.LocalOnly {
		return "off"
	}
	return "moderate"
}

func (e *Engine) imageSearchTool(ctx context.Context, t core.Task, query string, count int, safe string) (string, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return "", errors.New("image_search: query is missing")
	}
	if count <= 0 {
		count = 8
	}
	count = min(count, 16)
	safe = imageSafe(t, safe)
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	type source struct {
		name string
		fn   func() ([]imageResult, error)
	}
	// Over-fetch candidates: some tiles are dead or hotlink-blocked, and
	// a broken tile must be backfilled here, not discovered by the
	// person (dog gallery, Jan 1 2027: two ? tiles reached Ethan).
	pool := count*3 + 6
	sources := []source{
		{"DuckDuckGo", func() ([]imageResult, error) { return ddgImages(ctx, query, safe, pool) }},
		{"Openverse", func() ([]imageResult, error) { return openverseImages(ctx, query, safe, pool) }},
		{"Wikimedia Commons", func() ([]imageResult, error) { return wikimediaImages(ctx, query, pool) }},
	}
	// Sources throttle and challenge intermittently; one retry each.
	for i, s := range sources {
		fn := s.fn
		sources[i].fn = func() ([]imageResult, error) {
			out, err := fn()
			if err != nil {
				select {
				case <-time.After(900 * time.Millisecond):
				case <-ctx.Done():
					return out, err
				}
				if out2, err2 := fn(); err2 == nil {
					return out2, nil
				}
			}
			return out, err
		}
	}
	// Sequential: the indexes throttle bursts from one address, and a
	// picture search is not latency-critical.
	results := make([][]imageResult, len(sources))
	errs := make([]error, len(sources))
	for i, s := range sources {
		results[i], errs[i] = s.fn()
	}

	// Round-robin merge so one source does not fill the whole grid,
	// deduped by picture address, public addresses only.
	var merged []imageResult
	seen := map[string]bool{}
	used := []string{}
	for round := 0; len(merged) < pool; round++ {
		added := false
		for i := range sources {
			if round >= len(results[i]) || len(merged) >= pool {
				continue
			}
			r := results[i][round]
			full, err1 := url.Parse(r.Full)
			thumb, err2 := url.Parse(r.Thumb)
			src, err3 := url.Parse(r.Source)
			if err1 != nil || err2 != nil || err3 != nil || !previewPublic(full) || !previewPublic(thumb) {
				continue
			}
			key := strings.ToLower(full.Host + full.Path)
			if seen[key] {
				continue
			}
			seen[key] = true
			if !previewPublic(src) {
				r.Source = r.Full
			}
			r.Title = clip(strings.ReplaceAll(r.Title, "|", " "), 90)
			if r.Title == "" {
				r.Title = query
			}
			r.Credit = clip(strings.ReplaceAll(r.Credit, "|", " "), 90)
			merged = append(merged, r)
			added = true
			if round == 0 {
				used = append(used, sources[i].name)
			}
		}
		if !added {
			break
		}
	}
	merged, dropped := verifyImages(ctx, merged, count)
	if len(merged) == 0 {
		var why []string
		for i, s := range sources {
			if errs[i] != nil {
				why = append(why, s.name+": "+errs[i].Error())
			}
		}
		return "", fmt.Errorf("no pictures found for %q (%s); try other words", query, strings.Join(why, "; "))
	}

	var down []string
	for i, s := range sources {
		if errs[i] != nil {
			down = append(down, s.name+" unavailable")
		}
	}
	note := ""
	if len(down) > 0 {
		note = "; " + strings.Join(down, ", ")
	}
	var b strings.Builder
	if dropped > 0 {
		note += fmt.Sprintf("; %d broken candidate(s) dropped and backfilled", dropped)
	}
	fmt.Fprintf(&b, "%d pictures of %s, every tile load-verified through the chat image proxy (sources: %s%s; safe search %s). Complete with a sentence plus [[gallery:drop=<bad row numbers>;count=<wanted>]] (rows numbered from 1 in order below); the harness inserts these exact rows and backfills. Do not recopy or rewrite addresses. A keep/drop checker returns marks only, no gallery.\n\n```gallery\n%s | %d pictures\n",
		len(merged), query, strings.Join(used, ", "), note, safe, clip(strings.ReplaceAll(query, "|", " "), 60), len(merged))
	for _, r := range merged {
		fmt.Fprintf(&b, "%s | %s | %s | %s | %s\n", r.Title, r.Thumb, r.Full, r.Source, r.Credit)
	}
	b.WriteString("```")
	return b.String(), nil
}

// verifyImage loads one address exactly as chat's /preview/image proxy
// will, and says whether real image bytes came back. A var so tests can
// fixture broken tiles without a network.
var verifyImage = func(ctx context.Context, raw string) bool {
	_, ct, body, err := previewFetch(ctx, raw, 8<<20)
	if err != nil || !strings.HasPrefix(ct, "image/") || strings.Contains(ct, "svg") {
		return false
	}
	return imageMagic(body)
}

func imageMagic(b []byte) bool {
	switch {
	case len(b) > 3 && b[0] == 0xFF && b[1] == 0xD8 && b[2] == 0xFF: // jpeg
		return true
	case bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")):
		return true
	case bytes.HasPrefix(b, []byte("GIF8")):
		return true
	case len(b) > 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP":
		return true
	case len(b) > 12 && string(b[4:8]) == "ftyp" && (string(b[8:12]) == "avif" || string(b[8:12]) == "avis"):
		return true
	case bytes.HasPrefix(b, []byte("BM")):
		return true
	}
	return false
}

// verifyImages keeps the first count candidates whose tiles actually
// load, backfilling from the over-fetched pool. Thumb is what the grid
// draws; a broken full-size falls back to the verified thumb for the
// lightbox. Checks run concurrently in candidate order batches.
func verifyImages(ctx context.Context, candidates []imageResult, count int) (kept []imageResult, dropped int) {
	type verdict struct {
		r  imageResult
		ok bool
	}
	for len(kept) < count && len(candidates) > 0 {
		batch := candidates
		if len(batch) > count*2 {
			batch = batch[:count*2]
		}
		candidates = candidates[len(batch):]
		out := make([]verdict, len(batch))
		var wg sync.WaitGroup
		sem := make(chan struct{}, 8)
		for i, r := range batch {
			wg.Add(1)
			go func(i int, r imageResult) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				if !verifyImage(ctx, r.Thumb) {
					if r.Full != r.Thumb && verifyImage(ctx, r.Full) {
						r.Thumb = r.Full
					} else {
						return
					}
				}
				if r.Full != r.Thumb && !verifyImage(ctx, r.Full) {
					r.Full = r.Thumb
				}
				out[i] = verdict{r, true}
			}(i, r)
		}
		wg.Wait()
		for _, v := range out {
			if !v.ok {
				dropped++
				continue
			}
			if len(kept) < count {
				kept = append(kept, v.r)
			}
		}
	}
	return kept, dropped
}
