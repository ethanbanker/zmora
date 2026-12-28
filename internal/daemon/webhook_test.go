package daemon

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"zmora/internal/model"
)

func TestAWebhookGoesOnlyWhereItMay(t *testing.T) {
	for _, ok := range []string{"https://example.com/hook", "http://127.0.0.1:9/x", "http://[::1]:9/x", "http://localhost:9/x"} {
		if _, err := model.HookAddress(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{"http://example.com/hook", "http://10.0.0.5/x", "http://169.254.169.254/x", "ftp://example.com", "https://me:pw@example.com", "example.com/hook", "https://example.com/#x"} {
		if _, err := model.HookAddress(bad); err == nil {
			t.Errorf("took %s", bad)
		}
	}
	// A name that is not this machine's own does not get plain http by resolving to it.
	if model.LoopbackOnly("tcp", "10.0.0.5:80") == nil || model.LoopbackOnly("tcp", "127.0.0.1:80") != nil {
		t.Fatal("the dialer's check")
	}
}

func TestAWebhookFollowsNoRedirect(t *testing.T) {
	var elsewhere atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { elsewhere.Add(1) }))
	defer other.Close()
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
	}))
	defer hook.Close()
	address := hook.URL + "/hook/RECEIVERS-OWN-SECRET"
	err := postHook(context.Background(), address, strings.Repeat("s", 40), "1-x", HookMessage{Event: hookTest})
	if err == nil || elsewhere.Load() != 0 {
		t.Fatalf("%v, %d elsewhere", err, elsewhere.Load())
	}
	if strings.Contains(err.Error(), "RECEIVERS-OWN-SECRET") || strings.Contains(err.Error(), hook.URL) {
		t.Fatalf("the error names the address: %v", err)
	}
	if err := postHook(context.Background(), "http://example.com/hook", "s", "1-x", HookMessage{}); err == nil {
		t.Fatal("plain http went to another machine")
	}
}

func TestTitleIsOneLine(t *testing.T) {
	if got := title("  First line‮\nsecond line"); got != "First line‹U+202E›" {
		t.Fatalf("%q", got)
	}
}

// A server that runs for months sends many messages; none may leave a connection.
func TestAWebhookKeepsNoConnection(t *testing.T) {
	var open atomic.Int32
	hook := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	hook.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		switch s {
		case http.StateNew:
			open.Add(1)
		case http.StateClosed:
			open.Add(-1)
		}
	}
	hook.Start()
	defer hook.Close()
	for range 5 {
		if err := postHook(context.Background(), hook.URL, strings.Repeat("s", 40), "1-x", HookMessage{Event: hookTest}); err != nil {
			t.Fatal(err)
		}
	}
	for end := time.Now().Add(5 * time.Second); open.Load() != 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("%d connections are still open", open.Load())
		}
	}
}
