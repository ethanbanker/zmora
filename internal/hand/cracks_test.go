package hand

import (
	"context"
	"io"
	"net"
	"net/url"
	"strings"
	"testing"
)

// A refused fetch must not tell the model what a name resolved to, nor
// which resolver answered: that is the local network it may not reach.
func TestWebGetErrorsCarryNoNetworkInternals(t *testing.T) {
	err := publicOnly("tcp", "192.168."+"1.10:443", nil)
	if err == nil || strings.Contains(err.Error(), "192.168.") {
		t.Fatalf("publicOnly error leaks the address: %v", err)
	}
	dns := &url.Error{Op: "Get", URL: "http://thing.example/", Err: &net.DNSError{
		Err: "no such host", Name: "thing.example", Server: "192.168." + "1.1:53"}}
	if got := webError(dns); strings.Contains(got, "192.168.") || strings.Contains(got, "53") {
		t.Fatalf("DNS error leaks the resolver: %q", got)
	}
	op := &url.Error{Op: "Get", URL: "http://thing.example/", Err: &net.OpError{
		Op: "dial", Net: "tcp", Addr: &net.TCPAddr{IP: net.ParseIP("10.0.0.5"), Port: 80},
		Err: errRefused{}}}
	if got := webError(op); strings.Contains(got, "10.0.0.5") {
		t.Fatalf("dial error leaks the resolved address: %q", got)
	}
	res := webGet("http://127.0.0.1:9/", false)(context.Background(), io.Discard, nil)
	if res.code == 0 || strings.Contains(res.err, "127.0.0.1") {
		t.Fatalf("web_get to loopback: %+v", res)
	}
}

type errRefused struct{}

func (errRefused) Error() string { return "connection refused" }
