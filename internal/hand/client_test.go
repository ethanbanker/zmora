package hand

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Something else on the hand's port once passed for commands that had run.
func TestOnlyAHandCanSayACommandRan(t *testing.T) {
	id := strings.Repeat("a", 32)
	for name, tc := range map[string]struct{ ledger, version, body string }{
		"another server":  {"", "", `{"choices":[]}`},
		"another version": {"l", "2", `{"id":"` + id + `","state":"done"}`},
		"no state":        {"l", version, `{}`},
		"another call":    {"l", version, `{"id":"` + strings.Repeat("b", 32) + `","state":"done"}`},
		"unknown state":   {"l", version, `{"id":"` + id + `","state":"fine"}`},
	} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if tc.ledger != "" {
				w.Header().Set(ledgerHeader, tc.ledger)
				w.Header().Set(versionHeader, tc.version)
			}
			w.Write([]byte(tc.body))
		}))
		c := NewClient(s.URL, "t")
		if st, err := c.Get(context.Background(), id); err == nil {
			t.Errorf("%s: %+v was believed", name, st)
		}
		if st, err := c.Start(context.Background(), id, Request{}); err == nil {
			t.Errorf("%s: a start was believed: %+v", name, st)
		}
		s.Close()
	}
}
