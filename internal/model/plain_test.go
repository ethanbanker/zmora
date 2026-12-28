package model

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
)

// Whoever typed a wrong address is told what is wrong with it, not what Go calls it.
func TestAWrongAddressIsExplained(t *testing.T) {
	r := &Router{http: &http.Client{}}
	for address, want := range map[string]string{
		"http://127.0.0.1:1/v1":  "nothing is listening",
		"http://nope.invalid/v1": "no machine by that name",
	} {
		_, err := r.send(context.Background(), "GET", address, nil, nil)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", address, err)
		}
	}
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	if _, err := r.send(ctx, "GET", "http://127.0.0.1:1/v1", nil, nil); err == nil || strings.Contains(err.Error(), "deadline") {
		t.Errorf("too late: %v", err)
	}
}
