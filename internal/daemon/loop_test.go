package daemon

import (
	"crypto/tls"
	"net/http/httptest"
	"testing"
)

// A browser at the site's own name is sent to HTTPS once, and never again after it got
// there, whatever stands in front: else the page goes round and round.
func TestHTTPSIsAskedForOnceAndNeverInALoop(t *testing.T) {
	for _, c := range []struct {
		name, from, proto, visitor string
		tls, sendOn                bool
	}{
		{"a tunnel on this machine", "127.0.0.1:5000", "https", "", false, false},
		{"a tunnel from a public IPv6 address of this machine", "[2001:db8::7]:5000", "https", "", false, false},
		{"a tunnel from a public IPv4 address", "198.51.100.7:5000", "https", "", false, false},
		{"Cloudflare saying it in its own header only", "198.51.100.7:5000", "", `{"scheme":"https"}`, false, false},
		{"two proxies, the first one with HTTPS", "198.51.100.7:5000", "https, http", "", false, false},
		{"HTTPS right here", "198.51.100.7:5000", "", "", true, false},
		{"the browser used plain http through the proxy", "127.0.0.1:5000", "http", "", false, true},
		{"plain http straight from the internet", "198.51.100.7:5000", "", "", false, true},
		{"plain http from the own network", "10.0.0.23:5000", "", "", false, false},
	} {
		r := httptest.NewRequest("GET", "http://zmora.test/login", nil)
		r.RemoteAddr = c.from
		if c.proto != "" {
			r.Header.Set("X-Forwarded-Proto", c.proto)
		}
		if c.visitor != "" {
			r.Header.Set("Cf-Visitor", c.visitor)
		}
		if c.tls {
			r.TLS = &tls.ConnectionState{}
		}
		if got := cameUnencrypted(r); got != c.sendOn {
			t.Errorf("%s: sent to https %v, want %v", c.name, got, c.sendOn)
		}
	}
}
