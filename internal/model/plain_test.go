package model

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

// Whoever typed a wrong address is told what is wrong with it, not what Go calls it.
// The bad name is refused by an injected dialer, not real DNS: a
// wildcard resolver or proxy answering for nope.invalid made this
// fail (or hang) by environment, not by code.
func TestAWrongAddressIsExplained(t *testing.T) {
	dialer := &net.Dialer{}
	r := &Router{http: &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if strings.HasPrefix(addr, "nope.invalid:") {
				return nil, &net.OpError{Op: "dial", Net: network,
					Err: &net.DNSError{Err: "no such host", Name: "nope.invalid", IsNotFound: true}}
			}
			return dialer.DialContext(ctx, network, addr)
		},
	}}}
	for address, want := range map[string]string{
		"http://127.0.0.1:1/v1":  "nothing is listening",
		"http://nope.invalid/v1": "no machine by that name",
	} {
		_, err := r.send(context.Background(), "GET", address, nil, nil)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", address, err)
		}
		var un *unreachable
		if errors.As(err, &un) && un.sent {
			t.Errorf("%s: a dial failure counts as sent", address)
		}
	}
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	if _, err := r.send(ctx, "GET", "http://127.0.0.1:1/v1", nil, nil); err == nil || strings.Contains(err.Error(), "deadline") {
		t.Errorf("too late: %v", err)
	}
}
