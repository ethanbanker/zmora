package daemon

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestALinkFromHomeIsNeverLoopback(t *testing.T) {
	was := lanIP
	defer func() { lanIP = was }()
	lanIP = func() string { return "10.0.0.23" }
	for in, want := range map[string]string{":7790": "10.0.0.23:7790", "0.0.0.0:7790": "10.0.0.23:7790", "[::]:7790": "10.0.0.23:7790",
		"127.0.0.1:7790": "127.0.0.1:7790", "10.0.0.99:7790": "10.0.0.99:7790", "zmora.lan:7790": "zmora.lan:7790"} {
		if got := homeAt(in); got != want {
			t.Errorf("%s: %s, not %s", in, got, want)
		}
	}
	lanIP = func() string { return "" }
	if got := homeAt("0.0.0.0:7790"); got != "127.0.0.1:7790" {
		t.Errorf("no network at all: %s", got)
	}
}

// Links people and agents are given are made from the site address, the address the
// request came to, or homeAt. A loopback address written into the code of a page would
// send somebody on another machine nowhere: only the files that probe this machine's
// own model servers or tell a loopback visitor apart may name one.
func TestNoPageMakesALoopbackLink(t *testing.T) {
	// ownurl.go recognises a loopback fetch of Zmora's own API to answer it
	// from the record; it makes no link.
	allowed := map[string]bool{"reach.go": true, "start.go": true, "signin.go": true, "oauth.go": true, "settings.go": true, "cert.go": true, "ownurl.go": true}
	bad := regexp.MustCompile(`"(http://|https://)?(127\.0\.0\.1|localhost)[:/"]`)
	files, _ := filepath.Glob("*.go")
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") || allowed[f] {
			continue
		}
		b, _ := os.ReadFile(f)
		for i, line := range strings.Split(string(b), "\n") {
			if c := strings.Index(line, "//"); c >= 0 {
				line = line[:c]
			}
			if bad.MatchString(line) {
				t.Errorf("%s:%d makes a loopback address: %s", f, i+1, strings.TrimSpace(line))
			}
		}
	}
}

func TestTheSecondLookGoesBackToTheChat(t *testing.T) {
	for in, want := range map[string]string{"/c/t_4f27a666bf99": "/c/t_4f27a666bf99", "/rules#mode": "/rules#mode",
		"/c/../settings": "/me", "//evil.example/c/x": "/me", "/c/x?y=1": "/me", "https://x/c/y": "/me"} {
		if got := sureTo(in); got != want {
			t.Errorf("%s: %s, not %s", in, got, want)
		}
	}
}
