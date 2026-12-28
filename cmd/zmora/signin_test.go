package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"zmora/internal/core"
	"zmora/internal/daemon"
	"zmora/internal/fake"
	"zmora/internal/model"
)

// Signing in to the web page, and what may come back from a backup.

// copied is another browser with the same cookie as p, such as somebody who got hold of it.
func (p *person) copied() *person {
	u, _ := url.Parse(p.base)
	jar, _ := cookiejar.New(nil)
	jar.SetCookies(u, p.c.Jar.Cookies(u))
	return &person{p.r, p.base, &http.Client{Jar: jar, Timeout: 20 * time.Second}}
}

// loginForm is on the sign-in page and nowhere else. Not its words: they change, and
// then nobody ever looks signed out.
const loginForm = `action="/login"`

func (p *person) signedIn() bool {
	return !strings.Contains(p.get("/"), loginForm)
}

// browser signs in with a token, in a browser of its own.
func (r *rig) browser(base, token string) *person {
	r.t.Helper()
	jar, _ := cookiejar.New(nil)
	p := &person{r, base, &http.Client{Jar: jar, Timeout: 20 * time.Second}}
	p.must("/login", "token", token)
	return p
}

func webToken(r *rig) string {
	b, _ := os.ReadFile(r.data + "/web-token")
	return strings.TrimSpace(string(b))
}

func TestABackupCannotBeMadeIntoASession(t *testing.T) {
	r := newFresh(t)
	ada := r.signIn()
	copy := ada.copied()
	out, err := r.cli("backup")
	if err != nil {
		t.Fatal(out)
	}
	file := strings.TrimSpace(out)
	for name := range readTgz(t, file) {
		if strings.Contains(name, "session") {
			t.Errorf("the backup holds %s", name)
		}
	}
	kill9(r.daemon)
	if out, err := r.cli("restore", file); err != nil {
		t.Fatal(out)
	}
	r.startReal()
	copy.base = r.webBase()
	if copy.signedIn() {
		t.Fatal("a session from before the restore still works")
	}
	// The token itself is in the backup on purpose: it is how its owner signs in.
	if !r.browser(copy.base, webToken(r)).signedIn() {
		t.Fatal("cannot sign in after a restore")
	}
}

func TestSigningOutEndsTheSession(t *testing.T) {
	r := newFresh(t)
	ada := r.signIn()
	copy := ada.copied()
	all := func() int {
		var evs []core.Event
		if err := call(r.data, "GET", "/events", nil, &evs); err != nil || len(evs) == 0 {
			t.Fatal("no events", err)
		}
		return len(evs)
	}
	before := all()
	for _, path := range []string{"/", "/health", "/people", "/rules"} {
		ada.get(path)
	}
	if code, _ := ada.post("/logout", nil); code != 200 {
		t.Fatal("sign out:", code)
	}
	if ada.signedIn() || copy.signedIn() {
		t.Fatal("a copy of the cookie works after signing out")
	}
	if n := all(); n != before {
		t.Errorf("%d records for looking at pages and signing out", n-before)
	}
	kill9(r.daemon) // and it stays out after a restart
	r.startReal()
	copy.base = r.webBase()
	if copy.signedIn() {
		t.Fatal("the session is back after a restart")
	}

	// Everywhere: both browsers are out, and signing in again works.
	one, two := r.browser(copy.base, webToken(r)), r.browser(copy.base, webToken(r))
	if !strings.Contains(one.get("/people"), "Sign out everywhere") {
		t.Fatal("no Sign out everywhere on the person's own page")
	}
	one.must("/people/ada/signout")
	if one.signedIn() || two.signedIn() {
		t.Fatal("signed in after Sign out everywhere")
	}
	three := r.browser(copy.base, webToken(r))
	if !three.signedIn() {
		t.Fatal("cannot sign in again")
	}
	token := tokenRE.FindString(words(three.must("/people", "name", "Ben", "owner", "false")))
	ben := r.browser(copy.base, token)
	if code, _ := ben.post("/people/ada/signout", nil); code != 403 || !three.signedIn() {
		t.Fatal("ben signed ada out everywhere")
	}

	// A session ends after 30 days, however it is kept. Ben never signed out.
	key, _ := os.ReadFile(r.data + "/session-key")
	var c model.Config
	b, _ := os.ReadFile(r.data + "/config.json")
	json.Unmarshal(b, &c)
	who, _ := c.Person("ben")
	forged := func(age time.Duration) *person {
		issued := fmt.Sprint(time.Now().Add(-age).UnixNano())
		m := hmac.New(sha256.New, []byte(strings.TrimSpace(string(key))))
		fmt.Fprintf(m, "web session\nben\n%s\nabc\n%s", who.TokenHash, issued)
		u, _ := url.Parse(copy.base)
		jar, _ := cookiejar.New(nil)
		jar.SetCookies(u, []*http.Cookie{{Name: "zmora", Value: "ben.abc." + issued + "." + hex.EncodeToString(m.Sum(nil)), Path: "/"}})
		return &person{r, copy.base, &http.Client{Jar: jar, Timeout: 20 * time.Second}}
	}
	if !forged(29 * 24 * time.Hour).signedIn() {
		t.Fatal("a session of 29 days was refused, so this test is wrong")
	}
	if forged(31 * 24 * time.Hour).signedIn() {
		t.Fatal("a session of 31 days still works")
	}
}

// raw sends one request with this Host and does not follow redirects.
func (p *person) raw(method, host, path string, v url.Values) (int, string) {
	p.r.t.Helper()
	req, _ := http.NewRequest(method, p.base+path, strings.NewReader(v.Encode()))
	req.Host = host
	if method == "POST" {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", "http://"+host)
	}
	c := &http.Client{Jar: p.c.Jar, Transport: p.c.Transport, Timeout: 20 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Do(req)
	if err != nil {
		p.r.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestThePageAnswersOnlyToItsNames(t *testing.T) {
	r := newFresh(t)
	ada := r.signIn()
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(ada.base, "http://"))
	at := func(host string) string { return net.JoinHostPort(host, port) }
	if code, page := ada.raw("GET", at("evil.example"), "/", nil); code != 403 || !strings.Contains(words(page), "evil.example") || !strings.Contains(words(page), "Rules") {
		t.Fatalf("an unknown name: %d %s", code, words(page))
	}
	if code, _ := ada.raw("POST", at("evil.example"), "/halt", url.Values{"reason": {"x"}}); code != 403 {
		t.Fatal("a form was taken under an unknown name:", code)
	}
	for _, host := range []string{"localhost", "127.0.0.1", "LOCALHOST."} {
		if code, _ := ada.raw("GET", at(host), "/", nil); code != 200 && code != 303 {
			t.Errorf("%s: %d", host, code)
		}
	}
	if code, _ := ada.raw("GET", at("mybox"), "/login", nil); code != 403 {
		t.Fatal("a name nobody added:", code)
	}
	if !strings.Contains(ada.get("/rules"), `action="/rules/names"`) {
		t.Fatal("no place for names on the rules page")
	}
	ada.must("/rules/names", "names", "MyBox\nmybox.tail1234.ts.net")
	for _, host := range []string{"mybox", "mybox.tail1234.ts.net"} {
		if code, _ := ada.raw("GET", at(host), "/login", nil); code != 200 {
			t.Errorf("%s after it was added: %d", host, code)
		}
	}
	if code, _ := ada.raw("GET", at("evil.example"), "/login", nil); code != 403 {
		t.Fatal("other names work too")
	}
	b, _ := os.ReadFile(r.data + "/config.json")
	before := string(b)
	if code, _ := ada.post("/rules/names", url.Values{"names": {"http://mybox:7780"}}); code != 409 {
		t.Fatal("not a name, yet taken:", code)
	}
	if b, _ := os.ReadFile(r.data + "/config.json"); string(b) != before || !strings.Contains(before, `"mybox.tail1234.ts.net"`) {
		t.Fatalf("the names in the settings: %s", b)
	}
	// Nobody can take away this machine.
	ada.must("/rules/names", "names", "")
	if code, _ := ada.raw("GET", at("127.0.0.1"), "/login", nil); code != 200 {
		t.Fatal("locked out:", code)
	}
}

// On every address: any address works, a name does not, and the owner is told
// that it is not encrypted.
func TestOnEveryAddressTheOwnerIsToldItIsPlain(t *testing.T) {
	r := newRig(t)
	r.daemonArgs = []string{"--web", "0.0.0.0:0"}
	r.startDaemon()
	r.waitUp()
	var base string
	r.until(10*time.Second, "the web UI", func() bool {
		log, _ := os.ReadFile(r.dir() + "/log")
		m := regexp.MustCompile(`web UI on http://\S+:(\d+)`).FindSubmatch(log)
		if m != nil {
			base = "http://127.0.0.1:" + string(m[1])
		}
		return m != nil
	})
	ada := r.browser(base, webToken(r))
	ada.must("/people", "name", "Ada", "from", "setup")
	if page := words(ada.get("/health")); !strings.Contains(page, "not encrypted") || !strings.Contains(page, "https") {
		t.Fatalf("not told: %s", page)
	}
	// The same page over https has nothing to complain about.
	ada.base = strings.Replace(base, "http:", "https:", 1)
	ada.c.Transport = &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}
	ada.post("/login", url.Values{"token": {webToken(r)}})
	if page := words(ada.get("/health")); !strings.Contains(page, "Up for") || strings.Contains(page, "not encrypted") {
		t.Errorf("over https: %s", page)
	}
	ada.base, ada.c.Transport = base, nil
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(base, "http://"))
	if code, _ := ada.raw("GET", net.JoinHostPort("192.0.2.7", port), "/login", nil); code != 200 {
		t.Error("an address of this machine:", code)
	}
	if code, _ := ada.raw("GET", net.JoinHostPort("evil.example", port), "/login", nil); code != 403 {
		t.Error("a name:", code)
	}
	plain := newFresh(t) // on this machine only, nothing to say
	if page := words(plain.signIn().get("/health")); strings.Contains(page, "not encrypted") {
		t.Fatal(page)
	}
}

func TestUpServesHTTPS(t *testing.T) {
	r := newRig(t)
	if out, err := r.cli("up", "--cert", "x.pem"); err == nil || !strings.Contains(out, "--cert and --key go together") {
		t.Fatalf("a certificate without a key: %s", out)
	}
	if out, err := r.cli("help"); err != nil || !strings.Contains(out, "--cert FILE --key FILE") || !strings.Contains(out, "over http and https") {
		t.Fatalf("help: %s", out)
	}
	cert, key, pool := selfSigned(t, r.dir())
	kill9(r.hand)
	r.hand, r.hdir = nil, r.data+"/hand"
	up := r.spawn(nil, "up", "--data", r.data, "--work", r.work, "--web", "127.0.0.1:0", "--hand", r.ad, "--cert", cert, "--key", key)
	r.daemon = up
	t.Cleanup(func() { up.cmd.Process.Signal(syscall.SIGTERM); <-up.died })
	r.waitUp()
	log, _ := os.ReadFile(r.dir() + "/log")
	m := regexp.MustCompile(`web UI on (https://[0-9.:]+)`).FindSubmatch(log)
	if m == nil {
		t.Fatalf("not on https: %s", log)
	}
	base := string(m[1])
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar, Timeout: 20 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}}
	ada := &person{r, base, c}
	req, _ := http.NewRequest("POST", base+"/login", strings.NewReader(url.Values{"token": {webToken(r)}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", base)
	resp, err := c.Transport.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if cs := resp.Cookies(); len(cs) != 1 || !cs[0].Secure || !cs[0].HttpOnly {
		t.Fatalf("cookie %+v", cs)
	}
	u, _ := url.Parse(base)
	jar.SetCookies(u, resp.Cookies())
	ada.must("/people", "name", "Ada", "from", "setup")
	if page := words(ada.get("/health")); !strings.Contains(page, "Command runner") || strings.Contains(page, "not encrypted") {
		t.Fatalf("health: %s", page)
	}
	// Plain HTTP on that port gets nothing of the page.
	if resp, err := http.Get(strings.Replace(base, "https", "http", 1) + "/login"); err == nil {
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode == 200 || strings.Contains(string(b), loginForm) {
			t.Fatal("served without TLS:", resp.StatusCode)
		}
	}
}

func selfSigned(t *testing.T, dir string) (cert, key string, pool *x509.CertPool) {
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, BasicConstraintsValid: true, IsCA: true}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &k.PublicKey, k)
	if err != nil {
		t.Fatal(err)
	}
	kb, _ := x509.MarshalECPrivateKey(k)
	cert, key = filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	os.WriteFile(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600)
	os.WriteFile(key, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb}), 0o600)
	c, _ := x509.ParseCertificate(der)
	pool = x509.NewCertPool()
	pool.AddCert(c)
	return cert, key, pool
}

// from is a browser that connects from another address of this machine.
func (r *rig) from(base, addr string) *person {
	jar, _ := cookiejar.New(nil)
	d := &net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP(addr)}}
	return &person{r, base, &http.Client{Jar: jar, Timeout: 20 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, network, a string) (net.Conn, error) { return d.DialContext(ctx, network, a) }}}}
}

func TestWrongTokensSlowDownThatAddressOnly(t *testing.T) {
	r := newFresh(t)
	ada := r.signIn()
	guess := r.from(ada.base, "127.0.0.3")
	for i := range 10 {
		if code, _ := guess.post("/login", url.Values{"token": {fmt.Sprint("wrong-", i)}}); code != 401 {
			t.Fatalf("wrong token %d: %d", i, code)
		}
	}
	if code, page := guess.post("/login", url.Values{"token": {webToken(r)}}); code != 429 || !strings.Contains(words(page), "Wait a minute") {
		t.Fatalf("the eleventh try in a minute: %d %s", code, words(page))
	}
	if !r.from(ada.base, "127.0.0.2").browser(webToken(r)).signedIn() {
		t.Fatal("another address had to wait too")
	}
	if page := words(ada.get("/health")); !strings.Contains(page, "10 wrong tokens from 127.0.0.3") {
		t.Fatalf("the owner is not told: %s", page)
	}
	ben := r.browser(ada.base, tokenRE.FindString(words(ada.must("/people", "name", "Ben", "owner", "false"))))
	if strings.Contains(words(ben.get("/health")), "127.0.0.3") {
		t.Fatal("somebody who is not an owner sees it")
	}
}

func (p *person) browser(token string) *person {
	p.must("/login", "token", token)
	return p
}

func TestADecisionNeedsAPersonsName(t *testing.T) {
	r := newPhase2(t)
	kill9(r.daemon)
	os.WriteFile(r.data+"/config.json", mustJSON(model.Config{People: []model.Person{{Name: "ada", Owner: true}, {Name: "ben"}}}), 0o600)
	r.startDaemon()
	r.waitUp()
	id := r.must(brief(fake.Script{Turns: []fake.Turn{use("wipe_disk", tricky), finish()}}))
	a := r.waiting(id)
	decide := func(by, what string) error {
		return call(r.data, "POST", "/tasks/"+id+"/decide", daemon.Decision{CallID: a.CallID, Decision: what, Shown: a.Hash, By: by}, nil)
	}
	for _, by := range []string{"mallory", "", "ben"} {
		if err := decide(by, core.Approve); err == nil {
			t.Fatalf("%q approved deleting", by)
		}
	}
	if err := decide("mallory", core.Deny); err == nil || !strings.Contains(err.Error(), "nobody called") {
		t.Fatalf("an unknown name denied: %v", err)
	}
	if len(r.sent("wipe_disk")) != 0 {
		t.Fatal("it ran")
	}
	if err := decide("ada", core.Approve); err != nil {
		t.Fatal(err)
	}
	r.until(10*time.Second, "ran", func() bool { return len(r.sent("wipe_disk")) == 1 })
}

func readTgz(t *testing.T, file string) map[string][]byte {
	t.Helper()
	f, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]byte{}
	tr := tar.NewReader(z)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return out
		} else if err != nil {
			t.Fatal(err)
		}
		out[h.Name], _ = io.ReadAll(tr)
	}
}

func writeTgz(t *testing.T, file string, files map[string][]byte) {
	t.Helper()
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	w := tar.NewWriter(z)
	for name, data := range files {
		w.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: int64(len(data))})
		w.Write(data)
	}
	w.Close()
	z.Close()
	if err := os.WriteFile(file, b.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRestoreTakesOnlyABackup(t *testing.T) {
	r := newRig(t)
	r.startDaemon()
	r.waitUp()
	r.settled(r.create(fake.Script{Turns: []fake.Turn{finish()}}))
	out, err := r.cli("backup")
	if err != nil {
		t.Fatal(out)
	}
	good := readTgz(t, strings.TrimSpace(out))
	kill9(r.daemon)
	dir := t.TempDir()
	with := func(name string, data []byte) string {
		files := map[string][]byte{}
		for k, v := range good {
			files[k] = v
		}
		files[name] = data
		file := filepath.Join(dir, fmt.Sprint(len(name), "-", len(data), ".tgz"))
		writeTgz(t, file, files)
		return file
	}
	for _, x := range []struct {
		name string
		data []byte
	}{
		{"session-key", []byte(strings.Repeat("a", 64))},
		{"sessions.json", []byte("{}")},
		{"hand/ledger.db", []byte("x")},
		{"zmora.sock", []byte("x")},
		{"config.json", []byte(`{"people":[]` + strings.Repeat(" ", 5<<20) + `}`)},
	} {
		if out, err := r.cli("restore", with(x.name, x.data)); err == nil {
			t.Errorf("restored with %s: %s", x.name, out)
		}
	}
	cfg := []byte(`{"people":[],"providers":[],"chains":{},"daily_usd":{},"notify":["/bin/sh","-c","echo hi"],"claude_bin":"/opt/other/claude","skills_dir":"/srv/elsewhere"}`)
	risky := with("config.json", cfg)
	out, err = r.cli("restore", risky)
	if err == nil || !strings.Contains(out, "--trust") {
		t.Fatalf("restored programs without --trust: %s", out)
	}
	for _, x := range []string{"notify", "/bin/sh", "claude_bin", "/opt/other/claude", "skills_dir", "/srv/elsewhere"} {
		if !strings.Contains(out, x) {
			t.Errorf("%s is not said: %s", x, out)
		}
	}
	if es, _ := filepath.Glob(r.dir() + "/data.before-restore-*"); len(es) != 0 {
		t.Fatal("a refused restore moved the data")
	}
	if out, err := r.cli("restore", risky, "--trust"); err != nil || !strings.Contains(out, "/bin/sh") {
		t.Fatalf("with --trust: %v %s", err, out)
	}
	if b, _ := os.ReadFile(r.data + "/config.json"); !bytes.Equal(b, cfg) {
		t.Fatal("not the trusted settings")
	}
	// Skills inside the data folder are the backup's own.
	inside := with("config.json", []byte(`{"skills_dir":"`+r.data+`/skills/mine"}`))
	if out, err := r.cli("restore", inside); err != nil {
		t.Fatal(out)
	}
}

// The machine's own command line can let a phone in, without anybody typing a token.
func TestACodeFromTheCommandLineSignsIn(t *testing.T) {
	r := newFresh(t)
	ada := r.signIn()
	out, err := r.cli("code")
	code := regexp.MustCompile(`[A-Z2-9]{4}-[A-Z2-9]{4}`).FindString(out)
	if err != nil || code == "" {
		t.Fatalf("no code: %v %s", err, out)
	}
	if out, err := r.cli("code", "nobody"); err == nil {
		t.Errorf("a code for a person who does not exist: %s", out)
	}
	if n, _ := ada.copied().post("/login", url.Values{"token": {"AAAA-AAAA"}}); n != 401 {
		t.Errorf("a made-up code: %d", n)
	}
	phone := r.browser(ada.base, strings.ToLower(code))
	if !phone.signedIn() {
		t.Error("the code did not sign in")
	}
	if !ada.signedIn() {
		t.Error("the code signed out another browser")
	}
}

// Whoever installs this gets in with a short code. It is worth nothing once somebody is set up.
func TestTheFirstPersonSignsInWithACode(t *testing.T) {
	r := newFresh(t)
	code := regexp.MustCompile(`[A-Z2-9]{4}-[A-Z2-9]{4}`)
	first := code.FindString(r.cliOK("code"))
	p := r.browser(r.webBase(), first)
	if page := p.get("/setup"); strings.Contains(page, loginForm) {
		t.Fatal("the code did not open setup")
	}
	p.must("/people", "name", "Ada", "from", "setup")
	jar, _ := cookiejar.New(nil)
	other := &person{r, p.base, &http.Client{Jar: jar, Timeout: 20 * time.Second}}
	if n, _ := other.post("/login", url.Values{"token": {first}}); n != 401 {
		t.Errorf("the setup code still works: %d", n)
	}
}
