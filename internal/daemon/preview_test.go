package daemon

import (
	"net/url"
	"strings"
	"testing"
)

func TestPreviewPublic(t *testing.T) {
	for raw, want := range map[string]bool{
		"https://example.com/x": true, "http://192.168.1.1/": false,
		"http://localhost:8080/": false, "https://user:pw@example.com/": false,
		"ftp://example.com/": false, "https://intranet/": false,
		"http://[::1]/": false, "https://10.0.0.5/": false,
	} {
		u, _ := url.Parse(raw)
		if got := previewPublic(u); got != want {
			t.Errorf("%s: %v want %v", raw, got, want)
		}
	}
}

func TestParsePreview(t *testing.T) {
	p := parsePreview("https://example.com/post", []byte(`<head><title>T</title>
<meta property="og:title" content="Hello &amp; Co"><meta name="description" content="Desc">
<meta property="og:image" content="/img.png"><link rel="icon" href="/f.png"></head>`))
	if p.Title != "Hello & Co" || p.Desc != "Desc" || p.Image != "https://example.com/img.png" || p.Favicon != "https://example.com/f.png" {
		t.Fatalf("%+v", p)
	}
}

func TestProsePreviews(t *testing.T) {
	got := string(uiProse("Look:\nhttps://example.com/page\n\n![cat](https://example.com/cat.png)\n\nhttps://youtu.be/abc123_-X\n\nhttp://192.168.1.1/admin"))
	for _, want := range []string{`data-preview="https://example.com/page"`, `/preview/image?u=`, `data-embed="https://www.youtube-nocookie.com/embed/abc123_-X"`, "192.168.1.1"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %s", want, got)
		}
	}
	if strings.Contains(got, `data-preview="http://192`) {
		t.Error("private URL got a preview card")
	}
}
