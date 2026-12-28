package daemon

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"math/big"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"zmora/internal/name"
)

// A phone gives a page notices and a place on the home screen only over HTTPS it
// trusts. A machine at home has no name that a public authority would vouch for,
// so this makes an authority of its own, for this one install. The phone is told
// once to trust it. It can vouch only for addresses of private networks and for
// the names of this page: whoever steals its key cannot pose as a bank.

// CAFile holds the authority with its key.
const CAFile = "phone-ca.pem"

const (
	caYears  = 10
	leafDays = 397
)

var privateNets = []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "127.0.0.0/8", "169.254.0.0/16", "100.64.0.0/10", "fc00::/7", "fe80::/10", "::1/128"}

// Authority makes certificates for the web page of this install.
type Authority struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey

	mu   sync.Mutex
	made map[string]*tls.Certificate // by host
}

// OpenAuthority reads it, making one the first time. names are those the page
// answers to; it can never vouch for one that was not known when it was made.
func OpenAuthority(data string, names []string) (*Authority, error) {
	file := filepath.Join(data, CAFile)
	b, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		if b, err = newAuthority(names); err == nil {
			err = atomicWrite(file, b)
		}
	}
	if err != nil {
		return nil, err
	}
	a := &Authority{made: map[string]*tls.Certificate{}}
	pair, err := tls.X509KeyPair(b, b)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	key, ok := pair.PrivateKey.(*ecdsa.PrivateKey)
	if a.cert, err = x509.ParseCertificate(pair.Certificate[0]); err != nil || !ok || !a.cert.IsCA {
		return nil, fmt.Errorf("%s: not the certificate authority of this install", file)
	}
	a.key = key
	return a, nil
}

func newAuthority(names []string) ([]byte, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	serial, err := newSerial()
	if err != nil {
		return nil, err
	}
	host, _ := os.Hostname()
	who := pkix.Name{CommonName: strings.TrimSpace(name.App + " on " + host), Organization: []string{name.App}}
	c := &x509.Certificate{SerialNumber: serial, Subject: who, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().AddDate(caYears, 0, 0),
		IsCA: true, BasicConstraintsValid: true, MaxPathLenZero: true, KeyUsage: x509.KeyUsageCertSign,
		PermittedDNSDomainsCritical: true, PermittedDNSDomains: append([]string{"localhost", "local", "internal", "home.arpa"}, names...)}
	if host != "" {
		c.PermittedDNSDomains = append(c.PermittedDNSDomains, strings.ToLower(host))
	}
	for _, s := range privateNets {
		_, n, err := net.ParseCIDR(s)
		if err != nil {
			return nil, err
		}
		c.PermittedIPRanges = append(c.PermittedIPRanges, n)
	}
	der, err := x509.CreateCertificate(rand.Reader, c, c, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	return pemOf(der, key)
}

func pemOf(der []byte, key *ecdsa.PrivateKey) ([]byte, error) {
	k, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	pem.Encode(&b, &pem.Block{Type: "CERTIFICATE", Bytes: der})
	pem.Encode(&b, &pem.Block{Type: "PRIVATE KEY", Bytes: k})
	return b.Bytes(), nil
}

func newSerial() (*big.Int, error) {
	return rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
}

// DER is what a phone installs. It has no key in it.
func (a *Authority) DER() []byte { return a.cert.Raw }

// Fingerprint is how a person can tell that the phone got the right one.
func (a *Authority) Fingerprint() string {
	sum := sha256.Sum256(a.cert.Raw)
	var parts []string
	for _, b := range sum {
		parts = append(parts, fmt.Sprintf("%02X", b))
	}
	return strings.Join(parts, " ")
}

// Name is what the phone's settings call it.
func (a *Authority) Name() string { return a.cert.Subject.CommonName }

// mostCerts bounds what a stranger on the network can make this remember.
const mostCerts = 50

// CertFor makes the certificate for the address a browser asked for, at the time
// it asks: a home machine's address changes.
func (a *Authority) CertFor(h *tls.ClientHelloInfo) (*tls.Certificate, error) {
	host := strings.ToLower(strings.TrimSuffix(h.ServerName, "."))
	if host == "" { // browsers do not name an address
		ap, err := netip.ParseAddrPort(h.Conn.LocalAddr().String())
		if err != nil {
			return nil, err
		}
		host = ap.Addr().Unmap().WithZone("").String()
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if c := a.made[host]; c != nil && time.Until(c.Leaf.NotAfter) > 30*24*time.Hour {
		return c, nil
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	serial, err := newSerial()
	if err != nil {
		return nil, err
	}
	c := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: name.App}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().AddDate(0, 0, leafDays),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	if ip := net.ParseIP(host); ip != nil {
		c.IPAddresses = []net.IP{ip}
	} else {
		c.DNSNames = []string{host}
	}
	der, err := x509.CreateCertificate(rand.Reader, c, a.cert, &key.PublicKey, a.key)
	if err != nil {
		return nil, err
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	if len(a.made) >= mostCerts {
		clear(a.made)
	}
	a.made[host] = &tls.Certificate{Certificate: [][]byte{der, a.cert.Raw}, PrivateKey: key, Leaf: leaf}
	return a.made[host], nil
}

// Both answers HTTP and HTTPS on one port. A phone needs HTTPS, and has to get
// the certificate for it somewhere first.
func Both(ln net.Listener, c *tls.Config) net.Listener {
	b := &both{Listener: ln, tls: c, out: make(chan net.Conn), end: make(chan struct{})}
	go b.run()
	return b
}

type both struct {
	net.Listener
	tls  *tls.Config
	out  chan net.Conn
	end  chan struct{}
	once sync.Once
	err  error
}

func (b *both) run() {
	for {
		c, err := b.Listener.Accept()
		if err != nil {
			b.err = err
			b.once.Do(func() { close(b.end) })
			return
		}
		go func() {
			first := make([]byte, 1)
			c.SetReadDeadline(time.Now().Add(10 * time.Second))
			if n, err := c.Read(first); n != 1 || err != nil {
				c.Close()
				return
			}
			c.SetReadDeadline(time.Time{})
			var out net.Conn = &begun{Conn: c, first: first}
			if first[0] == 0x16 { // how every TLS connection begins, and no HTTP request
				out = tls.Server(out, b.tls)
			}
			select {
			case b.out <- out:
			case <-b.end:
				c.Close()
			}
		}()
	}
}

func (b *both) Accept() (net.Conn, error) {
	select {
	case c := <-b.out:
		return c, nil
	case <-b.end:
		return nil, b.err
	}
}

// begun is a connection whose first byte was read already.
type begun struct {
	net.Conn
	first []byte
}

func (c *begun) Read(p []byte) (int, error) {
	if len(c.first) > 0 && len(p) > 0 {
		n := copy(p, c.first)
		c.first = c.first[n:]
		return n, nil
	}
	return c.Conn.Read(p)
}
