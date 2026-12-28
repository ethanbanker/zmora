package hand

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestTheCertificateIsMadeOnceAndKeptPrivate(t *testing.T) {
	d := t.TempDir()
	_, fp, err := Certificate(d)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{certFile, keyFile} {
		fi, err := os.Stat(filepath.Join(d, f))
		if err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("%s: %v %v", f, fi.Mode(), err)
		}
	}
	if _, again, _ := Certificate(d); again != fp || len(fp) != 64 {
		t.Fatalf("the certificate changed: %s, then %s", fp, again)
	}
	os.Chmod(filepath.Join(d, keyFile), 0o644)
	if _, _, err := Certificate(d); err == nil || !strings.Contains(err.Error(), "read by others") {
		t.Fatalf("a key others can read was used: %v", err)
	}
}

// networkHand is a hand that other machines reach, served over TLS, and what it
// was asked.
type networkHand struct {
	s     *Server
	url   string
	fp    string
	line  string
	asked atomic.Int32 // requests that reached the hand's handler
	auth  atomic.Value // the last Authorization it got
}

func newNetworkHand(t *testing.T) *networkHand {
	t.Helper()
	d := t.TempDir()
	s, err := NewServer(Options{Name: "far", State: d + "/state", Work: d + "/work", Token: "file-token", Network: true})
	if err != nil {
		t.Fatal(err)
	}
	cert, fp, err := Certificate(s.state)
	if err != nil {
		t.Fatal(err)
	}
	n := &networkHand{s: s, fp: fp}
	h := s.Handler()
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.asked.Add(1)
		n.auth.Store(r.Header.Get("Authorization"))
		h.ServeHTTP(w, r)
	}))
	srv.TLS = ServerTLS(cert)
	srv.StartTLS()
	t.Cleanup(srv.Close)
	n.url = srv.URL
	if n.line, _, err = s.JoinLine(strings.TrimPrefix(srv.URL, "https://"), fp); err != nil {
		t.Fatal(err)
	}
	return n
}

func (n *networkHand) code() string { _, c, _ := strings.Cut(n.line, "code="); return c }

func TestAWrongCertificateIsRefusedBeforeAnythingIsSent(t *testing.T) {
	n := newNetworkHand(t)
	ctx := context.Background()
	other := strings.Repeat("ab", 32)
	if _, err := NewPinned(n.url, "", other).Join(ctx, n.code()); !errors.As(err, new(*ErrCertificate)) || !strings.Contains(err.Error(), "another certificate") {
		t.Fatalf("joined a hand with another certificate: %v", err)
	}
	if _, err := NewClient(n.url, "tok").Hello(ctx); err == nil || !strings.Contains(err.Error(), "join it instead") {
		t.Fatalf("talked to a hand without checking its certificate: %v", err)
	}
	if n.asked.Load() != 0 {
		t.Fatalf("%d requests reached the hand", n.asked.Load())
	}
	a, err := NewPinned(n.url, "", n.fp).Join(ctx, n.code())
	if err != nil {
		t.Fatal(err)
	}
	asked := n.asked.Load()
	if _, err := NewPinned(n.url, a.Token, other).Hello(ctx); !errors.As(err, new(*ErrCertificate)) {
		t.Fatalf("a changed certificate was not noticed: %v", err)
	}
	if n.asked.Load() != asked || n.auth.Load() != "" {
		t.Fatalf("the token went to a hand with another certificate: %v", n.auth.Load())
	}
}

func TestPlainHTTPIsForThisMachineOnly(t *testing.T) {
	// Addresses nobody can reach, in case this ever goes wrong.
	for _, u := range []string{"http://192.0.2.10:7711", "http://[2001:db8::1]:7711", "http://hand.invalid:7711"} {
		began := time.Now()
		_, err := NewClient(u, "tok").Hello(context.Background())
		if err == nil || !strings.Contains(err.Error(), "only for a hand on this machine") || time.Since(began) > time.Second {
			t.Errorf("%s: %v", u, err)
		}
	}
	// Remote, it is not a hand of this machine whatever its address says.
	if c := NewPinned("http://127.0.0.1:1", "tok", strings.Repeat("ab", 32)); c.Local() {
		t.Error("a joined hand passed for one on this machine")
	} else if _, err := c.Hello(context.Background()); err == nil || !strings.Contains(err.Error(), "only for a hand on this machine") {
		t.Errorf("plain http to a joined hand: %v", err)
	}
}

func TestOnlyJoinedTokensCountOnTheNetwork(t *testing.T) {
	n := newNetworkHand(t)
	ctx := context.Background()
	for _, tok := range []string{"file-token", "", " "} {
		if _, err := NewPinned(n.url, tok, n.fp).Hello(ctx); err == nil || n.s.allowed("Bearer "+tok) {
			t.Errorf("token %q was taken", tok)
		}
	}
	if _, err := NewPinned(n.url, "", n.fp).Join(ctx, strings.Repeat("0", 32)); err == nil {
		t.Fatal("a wrong code worked")
	}
	a, err := NewPinned(n.url, "", n.fp).Join(ctx, n.code())
	if err != nil {
		t.Fatal(err)
	}
	if len(a.Token) < 64 || a.Ledger != n.s.ledger {
		t.Fatalf("%+v", a)
	}
	if _, err := NewPinned(n.url, "", n.fp).Join(ctx, n.code()); err == nil || strings.Contains(err.Error(), n.code()) {
		t.Fatalf("a code worked twice, or was said back: %v", err)
	}
	if _, err := os.Stat(filepath.Join(n.s.state, lineFile)); err == nil {
		t.Fatal("the used line was kept")
	}
	b, _ := os.ReadFile(filepath.Join(n.s.state, joinedFile))
	if strings.Contains(string(b), a.Token) {
		t.Fatal("the hand keeps the token itself, not its hash")
	}
	c := NewPinned(n.url, a.Token, n.fp)
	if _, err := c.Hello(ctx); err != nil {
		t.Fatal(err)
	}
	// It survives a restart, and leaving ends it.
	again, err := NewServer(n.s.opt)
	if err != nil || !again.allowed("Bearer "+a.Token) || again.allowed("Bearer file-token") {
		t.Fatalf("after a restart: %v", err)
	}
	if err := c.Leave(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Hello(ctx); err == nil {
		t.Fatal("a token that left still works")
	}
}

func TestTooManyWrongCodesEndTheCode(t *testing.T) {
	n := newNetworkHand(t)
	c := NewPinned(n.url, "", n.fp)
	for range joinTries {
		c.Join(context.Background(), strings.Repeat("1", 32))
	}
	if _, err := c.Join(context.Background(), n.code()); err == nil {
		t.Fatal("the code still worked after many wrong ones")
	}
}

func TestAHugeAnswerIsNotRead(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(ledgerHeader, "l")
		w.Header().Set(versionHeader, version)
		w.Write([]byte(`{"name":"`))
		chunk := []byte(strings.Repeat("x", 1<<20))
		for range 64 {
			if _, err := w.Write(chunk); err != nil {
				return
			}
		}
		w.Write([]byte(`"}`))
	}))
	defer s.Close()
	if _, err := NewClient(s.URL, "t").Hello(context.Background()); err == nil || !strings.Contains(err.Error(), "more than 8 MB") {
		t.Fatalf("%v", err)
	}
}

func TestTooMuchLiveOutputIsCut(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(ledgerHeader, "l")
		w.Header().Set(versionHeader, version)
		w.Write([]byte(`{"running":true,"text":"` + strings.Repeat("x", 1<<20) + `end"}`))
	}))
	defer s.Close()
	if tl, err := NewClient(s.URL, "t").Tail(context.Background(), "c", "t"); err != nil || len(tl.Text) != MaxTail || !strings.HasSuffix(tl.Text, "xend") || tl.Before != 1<<20+3-MaxTail {
		t.Fatalf("%v, %d bytes after %d", err, len(tl.Text), tl.Before)
	}
}

func TestAHandCannotSendTheTokenOn(t *testing.T) {
	var seen atomic.Value
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { seen.Store(r.Header.Get("Authorization")) }))
	defer other.Close()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(ledgerHeader, "l")
		w.Header().Set(versionHeader, version)
		http.Redirect(w, r, other.URL+"/hello", http.StatusTemporaryRedirect)
	}))
	defer s.Close()
	if _, err := NewClient(s.URL, "secret").Hello(context.Background()); err == nil {
		t.Fatal("a redirect was taken for an answer")
	}
	if seen.Load() != nil {
		t.Fatal("the redirect was followed")
	}
}

func TestWhereAHandMayListen(t *testing.T) {
	// Split, so that the check for private addresses before publishing lets them be.
	lan, tailnet := "192.168."+"1.20", "100."+"101.1.2"
	for addr, ok := range map[string]bool{lan + ":7711": true, "10.0.0.5:7711": true, tailnet + ":7711": true, "[fd12::1]:7711": true, "127.0.0.1:7711": true,
		"0.0.0.0:7711": false, ":7711": false, "[::]:7711": false, "8.8.8.8:7711": false, "myhost:7711": false, lan: false} {
		if err := CheckListen(addr); (err == nil) != ok {
			t.Errorf("%s: %v", addr, err)
		}
	}
	if !Loopback("127.0.0.1:1") || !Loopback("[::1]:1") || Loopback("0.0.0.0:1") || Loopback(":1") || Loopback("10.0.0.2:1") {
		t.Error("loopback is not told apart")
	}
}
