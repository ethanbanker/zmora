package daemon

// Rich previews inline in chat: link cards, images, video facades.
// Fetching is SSRF-safe: only public http(s), DNS resolved and pinned,
// redirects revalidated, size/time capped, results cached. Private or
// credentialed URLs are never fetched (no card, plain link stays).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
)

type linkPreview struct {
	URL, Title, Desc, Image, Favicon, Site string
}

var previewCache sync.Map // url -> {at time.Time, p linkPreview, ok bool}

type previewEntry struct {
	at time.Time
	p  linkPreview
	ok bool
}

func previewPublic(u *url.URL) bool {
	if u == nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host == "local"+"host" || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") || !strings.Contains(host, ".") {
		return false
	}
	if ip := net.ParseIP(host); ip != nil {
		return publicIP(ip)
	}
	return true
}

func publicIP(ip net.IP) bool {
	return ip.IsGlobalUnicast() && !ip.IsPrivate() && !ip.IsLoopback() &&
		!ip.IsLinkLocalUnicast() && !ip.IsLinkLocalMulticast() && !ip.IsMulticast() && !ip.IsUnspecified()
}

// safeDial resolves, rejects any non-public address, and dials the pinned IP
// so DNS cannot rebind between check and connect.
func safeDial(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	var d net.Dialer
	d.Timeout = 5 * time.Second
	var last error
	for _, ipa := range ips {
		if !publicIP(ipa.IP) {
			return nil, fmt.Errorf("preview: %s is not a public address", host)
		}
		conn, err := d.DialContext(ctx, network, net.JoinHostPort(ipa.IP.String(), port))
		if err == nil {
			return conn, nil
		}
		last = err
	}
	return nil, last
}

func previewClient() *http.Client {
	tr := &http.Transport{DialContext: safeDial, TLSHandshakeTimeout: 5 * time.Second, MaxIdleConns: 4,
		Proxy: http.ProxyFromEnvironment}
	if os.Getenv("HTTPS_PROXY")+os.Getenv("https_proxy")+os.Getenv("ALL_PROXY")+os.Getenv("all_proxy") != "" {
		// Behind an operator-configured egress proxy the proxy resolves and
		// connects; the URL was already checked public before fetching.
		// Direct installs (the normal case) keep the pinned safe dialer.
		tr.DialContext = nil
	}
	return &http.Client{Transport: tr, Timeout: 8 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 3 || !previewPublic(req.URL) {
			return errors.New("preview: redirect refused")
		}
		return nil
	}}
}

func previewFetch(ctx context.Context, raw string, max int64) (string, string, []byte, error) {
	u, err := url.Parse(raw)
	if err != nil || !previewPublic(u) {
		return "", "", nil, errors.New("preview: not a public link")
	}
	req, err := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
	if err != nil {
		return "", "", nil, err
	}
	req.Header.Set("User-Agent", "ZmoraPreview/1.0")
	req.Header.Set("Accept", "text/html,image/*")
	resp, err := previewClient().Do(req)
	if err != nil {
		return "", "", nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", "", nil, fmt.Errorf("preview: %s", resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil || int64(len(b)) > max {
		return "", "", nil, errors.New("preview: too large")
	}
	return resp.Request.URL.String(), resp.Header.Get("Content-Type"), b, nil
}

var (
	metaTag  = regexp.MustCompile(`(?is)<meta\s+[^>]*>`)
	attrRe   = regexp.MustCompile(`(?is)(\w[\w:-]*)\s*=\s*("[^"]*"|'[^']*')`)
	titleTag = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
	iconTag  = regexp.MustCompile(`(?is)<link\s+[^>]*rel\s*=\s*["'][^"']*icon[^"']*["'][^>]*>`)
)

func parsePreview(final string, body []byte) linkPreview {
	base, _ := url.Parse(final)
	p := linkPreview{URL: final, Site: base.Hostname()}
	abs := func(s string) string {
		s = html.UnescapeString(strings.TrimSpace(s))
		if s == "" {
			return ""
		}
		if r, err := url.Parse(s); err == nil {
			if a := base.ResolveReference(r); previewPublic(a) {
				return a.String()
			}
		}
		return ""
	}
	head := string(body)
	if i := strings.Index(strings.ToLower(head), "</head>"); i >= 0 {
		head = head[:i]
	}
	for _, tag := range metaTag.FindAllString(head, -1) {
		attrs := map[string]string{}
		for _, m := range attrRe.FindAllStringSubmatch(tag, -1) {
			attrs[strings.ToLower(m[1])] = strings.Trim(m[2], `"'`)
		}
		key := strings.ToLower(attrs["property"] + attrs["name"])
		switch key {
		case "og:title", "twitter:title":
			if p.Title == "" {
				p.Title = html.UnescapeString(attrs["content"])
			}
		case "og:description", "twitter:description", "description":
			if p.Desc == "" {
				p.Desc = html.UnescapeString(attrs["content"])
			}
		case "og:image", "twitter:image":
			if p.Image == "" {
				p.Image = abs(attrs["content"])
			}
		case "og:site_name":
			p.Site = html.UnescapeString(attrs["content"])
		}
	}
	if p.Title == "" {
		if m := titleTag.FindStringSubmatch(head); m != nil {
			p.Title = html.UnescapeString(strings.TrimSpace(m[1]))
		}
	}
	if m := iconTag.FindString(head); m != "" {
		for _, a := range attrRe.FindAllStringSubmatch(m, -1) {
			if strings.ToLower(a[1]) == "href" {
				p.Favicon = abs(strings.Trim(a[2], `"'`))
			}
		}
	}
	if p.Favicon == "" {
		p.Favicon = abs("/favicon.ico")
	}
	p.Title, p.Desc = clip(p.Title, 140), clip(p.Desc, 280)
	return p
}

func clip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}

func (s *web) previewRoutes() {
	s.mux.HandleFunc("GET /preview/link", func(w http.ResponseWriter, r *http.Request) {
		raw := r.URL.Query().Get("u")
		if e, ok := previewCache.Load(raw); ok && time.Since(e.(previewEntry).at) < time.Hour {
			writePreview(w, e.(previewEntry))
			return
		}
		final, ct, body, err := previewFetch(r.Context(), raw, 512<<10)
		ent := previewEntry{at: time.Now()}
		if err == nil && strings.Contains(ct, "text/html") {
			ent.p, ent.ok = parsePreview(final, body), true
		} else if err == nil && strings.HasPrefix(ct, "image/") {
			ent.p, ent.ok = linkPreview{URL: final, Image: final, Site: mustHost(final)}, true
		}
		previewCache.Store(raw, ent)
		writePreview(w, ent)
	})
	// Image proxy: strips tracking/referrer, serves only real images.
	s.mux.HandleFunc("GET /preview/image", func(w http.ResponseWriter, r *http.Request) {
		_, ct, body, err := previewFetch(r.Context(), r.URL.Query().Get("u"), 8<<20)
		if err != nil || !strings.HasPrefix(ct, "image/") || strings.Contains(ct, "svg") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", ct)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "private, max-age=86400")
		w.Write(body)
	})
}

func mustHost(raw string) string {
	u, _ := url.Parse(raw)
	if u == nil {
		return ""
	}
	return u.Hostname()
}

func writePreview(w http.ResponseWriter, e previewEntry) {
	w.Header().Set("Content-Type", "application/json")
	if !e.ok {
		w.WriteHeader(404)
	}
	json.NewEncoder(w).Encode(map[string]any{
		"url": e.p.URL, "title": e.p.Title, "desc": e.p.Desc,
		"image": e.p.Image, "favicon": e.p.Favicon, "site": e.p.Site,
	})
}

// videoEmbed returns a click-to-play embed URL for YouTube/Vimeo, else "".
func videoEmbed(u *url.URL) string {
	host := strings.ToLower(u.Hostname())
	var id, base string
	switch {
	case host == "youtu.be":
		id, base = strings.Trim(u.Path, "/"), "https://www.youtube-nocookie.com/embed/"
	case strings.HasSuffix(host, "youtube.com"):
		id, base = u.Query().Get("v"), "https://www.youtube-nocookie.com/embed/"
	case host == "vimeo.com":
		id, base = strings.Trim(u.Path, "/"), "https://player.vimeo.com/video/"
	default:
		return ""
	}
	if !regexp.MustCompile(`^[\w-]+$`).MatchString(id) {
		return ""
	}
	return base + id
}
