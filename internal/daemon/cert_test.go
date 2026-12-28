package daemon

import (
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type from struct {
	net.Conn
	at net.Addr
}

func (f from) LocalAddr() net.Addr { return f.at }

func TestOnePortAnswersBothAndVouchesOnlyForHome(t *testing.T) {
	d := t.TempDir()
	a, err := OpenAuthority(d, []string{"zmora.example.net"})
	if err != nil {
		t.Fatal(err)
	}
	if again, err := OpenAuthority(d, nil); err != nil || again.Fingerprint() != a.Fingerprint() {
		t.Fatal("a phone would have to trust it anew", err)
	}
	if st, _ := os.Stat(filepath.Join(d, CAFile)); st.Mode().Perm() != 0o600 {
		t.Error("others can read the key:", st.Mode())
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, map[bool]string{true: "safe", false: "plain"}[r.TLS != nil])
	})}
	go srv.Serve(Both(ln, &tls.Config{GetCertificate: a.CertFor}))
	defer srv.Close()
	ca, err := x509.ParseCertificate(a.DER())
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(ca)
	get := func(url, name string) (string, error) {
		c := http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, ServerName: name}}}
		res, err := c.Get(url)
		if err != nil {
			return "", err
		}
		defer res.Body.Close()
		b, err := io.ReadAll(res.Body)
		return string(b), err
	}
	at := ln.Addr().String()
	if s, err := get("http://"+at, ""); s != "plain" {
		t.Error(s, err)
	}
	for _, name := range []string{"", "box.local", "zmora.example.net"} {
		if s, err := get("https://"+at, name); s != "safe" {
			t.Error(name, s, err)
		}
	}
	// What a thief of the key could try.
	for _, name := range []string{"bank.example.com", "example.net"} {
		if _, err := get("https://"+at, name); err == nil || !strings.Contains(err.Error(), "not permitted") {
			t.Errorf("vouched for %s: %v", name, err)
		}
	}
	for at, ok := range map[string]bool{"10.0.0.5": true, "100.64.0.9": true, "8.8.8.8": false} {
		c, err := a.CertFor(&tls.ClientHelloInfo{Conn: from{at: &net.TCPAddr{IP: net.ParseIP(at), Port: 1}}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.Leaf.Verify(x509.VerifyOptions{Roots: pool, DNSName: at}); (err == nil) != ok {
			t.Errorf("%s: %v", at, err)
		}
	}
}
