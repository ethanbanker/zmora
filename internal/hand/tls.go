package hand

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// A hand that other machines reach serves TLS with a key it made itself. The
// daemon knows the certificate by its SHA-256 from joining, and checks that and
// nothing else: no names, no dates, no authority. Plain http is for a hand on
// the daemon's own machine.

const (
	certFile = "tls-cert.pem"
	keyFile  = "tls-key.pem"

	maxAnswer  = 8 << 20 // the largest answer read from a hand
	maxHeaders = 64 << 10
)

// Certificate loads the hand's key and certificate from its state folder, and
// makes them the first time. It refuses files others can read.
func Certificate(state string) (tls.Certificate, string, error) {
	cp, kp := filepath.Join(state, certFile), filepath.Join(state, keyFile)
	_, cerr := os.Stat(cp)
	_, kerr := os.Stat(kp)
	if errors.Is(cerr, os.ErrNotExist) || errors.Is(kerr, os.ErrNotExist) {
		if err := makeCertificate(cp, kp); err != nil {
			return tls.Certificate{}, "", err
		}
	}
	for _, p := range []string{cp, kp} {
		fi, err := os.Stat(p)
		if err != nil {
			return tls.Certificate{}, "", err
		}
		if fi.Mode().Perm()&0o077 != 0 {
			return tls.Certificate{}, "", fmt.Errorf("%s can be read by others; make it readable by this user only (chmod 600 %s)", p, p)
		}
	}
	pair, err := tls.LoadX509KeyPair(cp, kp)
	if err != nil {
		return tls.Certificate{}, "", fmt.Errorf("the hand's certificate: %w", err)
	}
	return pair, Fingerprint(pair.Certificate[0]), nil
}

func makeCertificate(cp, kp string) error {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return err
	}
	now := time.Now()
	tmpl := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: "zmora hand"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(100, 0, 0),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return err
	}
	kb, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return err
	}
	// The key first: a certificate without its key would be of no use.
	if err := writeDurable(kp, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kb})); err != nil {
		return err
	}
	return writeDurable(cp, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

// Fingerprint is the SHA-256 of a certificate, in hex.
func Fingerprint(der []byte) string {
	h := sha256.Sum256(der)
	return hex.EncodeToString(h[:])
}

// ServerTLS is how a hand serves: TLS 1.3 only, and no session tickets, so each
// connection shows the certificate again.
func ServerTLS(c tls.Certificate) *tls.Config {
	return &tls.Config{Certificates: []tls.Certificate{c}, MinVersion: tls.VersionTLS13, SessionTicketsDisabled: true}
}

// Loopback reports whether a listen address is only on this machine.
func Loopback(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	return err == nil && loopbackHost(host)
}

func loopbackHost(host string) bool {
	a, err := netip.ParseAddr(host)
	return host == "localhost" || (err == nil && a.IsLoopback())
}

// CheckListen refuses an address a hand must not listen on: one on the internet,
// or every address at once, which could be one.
func CheckListen(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("%s is not an address with a port, such as 10.0.0.6:7711", addr)
	}
	if host == "localhost" {
		return nil
	}
	a, err := netip.ParseAddr(host)
	switch {
	case err != nil:
		return fmt.Errorf("give the hand an IP address of this machine to listen on, not the name %q", host)
	case a.IsUnspecified():
		return fmt.Errorf("give the hand one address of this machine on your own network, not %s: that would be every address, and one may be on the internet", host)
	case !Nearby(a):
		return fmt.Errorf("%s is on the internet; a hand must never be reachable from there. Use an address of your own network or of Tailscale", a)
	}
	return nil
}

var tailscale = netip.MustParsePrefix("100.64.0.0/10")

// Nearby is an address on this machine, the local network or Tailscale.
func Nearby(a netip.Addr) bool {
	a = a.Unmap()
	return a.IsLoopback() || a.IsPrivate() || a.IsLinkLocalUnicast() || tailscale.Contains(a)
}

// ErrCertificate is a hand that showed another certificate than the one it
// joined with. Nothing was sent to it.
type ErrCertificate struct{ URL, Want, Got string }

func (e *ErrCertificate) Error() string {
	return fmt.Sprintf("the hand at %s showed another certificate than the one it joined with (sha256 %s, not %s). Nothing was sent to it. "+
		"If its machine was set up again, remove the hand here and join it again; if not, something may be in between", e.URL, short(e.Got), short(e.Want))
}

func short(fp string) string { return fp[:min(len(fp), 16)] }

// NewPinned is a client for a hand on another machine, known by the SHA-256 of
// its certificate.
func NewPinned(rawURL, token, pin string) *Client {
	c := &Client{URL: strings.TrimRight(rawURL, "/"), Token: token, Pin: pin, Remote: true}
	c.HTTP = c.transport()
	return c
}

// transport talks to one hand and to nothing else: no proxy, no redirects, no
// certificate but the one pinned.
func (c *Client) transport() *http.Client {
	t := &http.Transport{MaxResponseHeaderBytes: maxHeaders, TLSHandshakeTimeout: 10 * time.Second, IdleConnTimeout: time.Minute}
	if c.Pin != "" {
		want := c.Pin
		t.TLSClientConfig = &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS13,
			VerifyConnection: func(cs tls.ConnectionState) error {
				got := ""
				if len(cs.PeerCertificates) > 0 {
					got = Fingerprint(cs.PeerCertificates[0].Raw)
				}
				if subtle.ConstantTimeCompare([]byte(got), []byte(want)) != 1 {
					return &ErrCertificate{URL: c.URL, Want: want, Got: got}
				}
				return nil
			}}
	}
	return &http.Client{Timeout: 15 * time.Second, Transport: t,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// safe says why nothing may be sent to the hand at all.
func (c *Client) safe() error {
	u, err := url.Parse(c.URL)
	if err != nil {
		return err
	}
	switch {
	case u.Scheme == "https" && c.Pin == "":
		return fmt.Errorf("there is no certificate to check the hand at %s against; join it instead", c.URL)
	case u.Scheme == "https":
		return nil
	case u.Scheme == "http" && loopbackHost(u.Hostname()) && !c.Remote:
		return nil
	case u.Scheme == "http":
		return fmt.Errorf("plain http is only for a hand on this machine, not %s: a hand on another machine is joined, and encrypted", c.URL)
	}
	return fmt.Errorf("%s is not the address of a hand", c.URL)
}
