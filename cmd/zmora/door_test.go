package main

import (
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
	"html"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"zmora/internal/core"
	"zmora/internal/sso/mock"
	"zmora/internal/webauthn"
	"zmora/internal/webauthn/softkey"
)

const siteName = "zmora.test"

// front is what stands before an open site: a proxy that ends HTTPS and says who
// it speaks for.
type front struct {
	r    *rig
	addr string
}

func (r *rig) front() *front {
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		to, _ := url.Parse(r.webBase())
		(&httputil.ReverseProxy{Rewrite: func(p *httputil.ProxyRequest) {
			p.SetURL(to)
			p.Out.Host = p.In.Host
			p.Out.Header.Del("X-Test-From")
			if from := p.In.Header.Get("X-Test-From"); from != "nobody says" {
				p.Out.Header["X-Forwarded-For"] = append(p.In.Header["X-Forwarded-For"], from)
			} else {
				p.Out.Header.Set("X-Real-Ip", "203.0.113.9")
			}
			p.Out.Header.Set("X-Forwarded-Proto", "https")
		}}).ServeHTTP(w, q)
	}))
	s.StartTLS()
	r.t.Cleanup(s.Close)
	return &front{r, s.Listener.Addr().String()}
}

type fromAddr struct {
	http.RoundTripper
	from string
}

func (f fromAddr) RoundTrip(q *http.Request) (*http.Response, error) {
	q = q.Clone(q.Context())
	q.Header.Set("X-Test-From", f.from)
	return f.RoundTripper.RoundTrip(q)
}

// visitor is a new browser somewhere on the internet.
func (f *front) visitor(from string) *person {
	jar, _ := cookiejar.New(nil)
	tr := &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, DialContext: func(ctx context.Context, network, a string) (net.Conn, error) {
		if strings.HasPrefix(a, siteName) {
			a = f.addr
		}
		return (&net.Dialer{}).DialContext(ctx, network, a)
	}}
	return &person{f.r, "https://" + siteName, &http.Client{Jar: jar, Timeout: 20 * time.Second, Transport: fromAddr{tr, from}}}
}

func (p *person) copiedAway() *person {
	u, _ := url.Parse(p.base)
	jar, _ := cookiejar.New(nil)
	jar.SetCookies(u, p.c.Jar.Cookies(u))
	return &person{p.r, p.base, &http.Client{Jar: jar, Timeout: 20 * time.Second, Transport: p.c.Transport}}
}

func (p *person) json(path string, kv ...string) (int, map[string]any) {
	p.r.t.Helper()
	v := url.Values{}
	for i := 0; i < len(kv); i += 2 {
		v.Set(kv[i], kv[i+1])
	}
	code, b := p.post(path, v)
	var x map[string]any
	if json.Unmarshal([]byte(b), &x) != nil {
		x = map[string]any{"error": b}
	}
	return code, x
}

func challengeOf(x map[string]any) []byte {
	s, _ := x["challenge"].(string)
	b, _ := webauthn.B64.DecodeString(s)
	return b
}

// makes has the browser make a passkey, as pass.js does.
func (p *person) makes(k *softkey.Key, name string) (int, map[string]any) {
	p.r.t.Helper()
	code, x := p.json("/pass/new", "name", name)
	if code != 200 {
		return code, x
	}
	return p.json("/pass/keep", "client", webauthn.B64.EncodeToString(softkey.Client("webauthn.create", challengeOf(x), p.base)), "att", webauthn.B64.EncodeToString(k.Create(siteName)))
}

func shown(k *softkey.Key, challenge []byte, origin string) []string {
	c := softkey.Client("webauthn.get", challenge, origin)
	auth, sig := k.Sign(siteName, c)
	e := webauthn.B64.EncodeToString
	return []string{"id", e(k.ID), "client", e(c), "auth", e(auth), "sig", e(sig)}
}

func (p *person) taps(k *softkey.Key) (int, map[string]any) {
	p.r.t.Helper()
	_, x := p.json("/pass/ask")
	return p.json("/pass/in", shown(k, challengeOf(x), p.base)...)
}

// in tells whether this browser sees the pages behind the door.
func (p *person) in() bool {
	code, page := p.page("/me")
	return code == 200 && strings.Contains(page, "Your account") && !strings.Contains(page, `data-page="door"`)
}

func (p *person) page(path string) (int, string) {
	req, _ := http.NewRequest("GET", p.base+path, nil)
	return p.do(req)
}

func wants(t *testing.T, what string, code, want int, got any) {
	t.Helper()
	if code != want {
		t.Fatalf("%s: %d instead of %d: %v", what, code, want, got)
	}
}

var linkRE = regexp.MustCompile(`https://` + siteName + `/join#[A-Za-z0-9_-]+`)

func (r *rig) invite(args ...string) string {
	r.t.Helper()
	l := linkRE.FindString(r.cliOK(append([]string{"invite"}, args...)...))
	if l == "" {
		r.t.Fatal("no link")
	}
	return l
}

var recoveryRE = regexp.MustCompile(`\b[A-Z2-7]{4}(-[A-Z2-7]{4}){3}\b`)

// joins opens an invite, makes a passkey and returns it with the recovery codes.
func (p *person) joins(link, name string) (*softkey.Key, []string) {
	p.r.t.Helper()
	p.must("/join", "invite", link)
	k := softkey.New(-7)
	code, x := p.makes(k, name)
	wants(p.r.t, "making a passkey for "+name, code, 200, x)
	codes := recoveryRE.FindAllString(words(p.get(x["to"].(string))), -1)
	p.must("/codes")
	return k, codes
}

// openSite is an install on the internet with ada, who made herself its owner.
func openSite(t *testing.T) (r *rig, f *front, ada *person, key *softkey.Key, codes []string) {
	r = newFresh(t)
	f = r.front()
	r.cliOK("site", "https://"+siteName, "--open")
	ada = f.visitor("203.0.113.1")
	key, codes = ada.joins(r.invite(), "Ada")
	return
}

func (r *rig) accountEvents() string {
	var all []string
	for _, ev := range r.events(core.EvAccount) {
		all = append(all, string(ev.Payload))
	}
	return strings.Join(all, "\n")
}

func TestOnlyAnInviteAndAPasskeyOpenAPublicSite(t *testing.T) {
	r := newFresh(t)
	f := r.front()
	r.cliOK("site", "https://"+siteName, "--open")
	x := f.visitor("203.0.113.66")
	// Nothing that is not a passkey gets anybody in, not even the token of setup.
	page := x.get("/login")
	for _, no := range []string{`name="token"`, "/login/ask", "Sign-in code"} {
		if strings.Contains(page, no) {
			t.Errorf("the sign-in page of an open site has %q", no)
		}
	}
	for path, v := range map[string]url.Values{"/login": {"token": {webToken(r)}}, "/login/ask": {}, "/people": {"name": {"Mallory"}}, "/setup": {}} {
		if x.post(path, v); x.in() {
			t.Fatalf("%s let a stranger in", path)
		}
	}
	if out, err := r.cli("code"); err == nil {
		t.Errorf("an open site made a code: %s", out)
	}
	if code, a := x.json("/pass/new", "name", "Mallory"); code != 401 {
		t.Errorf("a passkey without an invite: %d %v", code, a)
	}
	if code, _ := x.post("/join", url.Values{"invite": {"nothing"}}); code != 403 {
		t.Errorf("a wrong invite: %d", code)
	}

	link := r.invite()
	ada, late := f.visitor("203.0.113.1"), f.visitor("203.0.113.2")
	late.must("/join", "invite", link)
	key, codes := ada.joins(link, "Ada")
	if len(codes) != 10 || !ada.in() {
		t.Fatalf("%d recovery codes, in: %v", len(codes), ada.in())
	}
	if again := recoveryRE.FindString(words(ada.get("/codes"))); again != "" {
		t.Error("the recovery codes are shown a second time")
	}
	// The link worked once, also for a browser that had it open before.
	if code, a := late.makes(softkey.New(-7), "Late"); code != 409 || late.in() {
		t.Errorf("a used invite: %d %v", code, a)
	}
	if code, _ := late.post("/join", url.Values{"invite": {link}}); code != 403 {
		t.Errorf("a used link: %d", code)
	}
	ada.must("/access/site", "address", "https://"+siteName, "open", "1")

	// Coming back takes the passkey, and only an answer to this very question.
	back := f.visitor("203.0.113.3")
	_, q := back.json("/pass/ask")
	c := challengeOf(q)
	if code, a := back.json("/pass/in", shown(key, c, "https://zmora.evil")...); code != 403 {
		t.Errorf("a passkey shown at another site: %d %v", code, a)
	}
	if code, a := back.json("/pass/in", shown(key, c, back.base)...); code != 409 || back.in() {
		t.Errorf("a question answered twice: %d %v", code, a)
	}
	thief := softkey.New(-7)
	if code, _ := back.taps(thief); code != 403 {
		t.Error("an unknown passkey got in")
	}
	thief.ID = key.ID
	if code, _ := back.taps(thief); code != 403 || back.in() {
		t.Error("a passkey with the right name and the wrong key got in")
	}
	weak := *key
	weak.Flags &^= 0x04
	if code, _ := back.taps(&weak); code != 403 || back.in() {
		t.Error("a passkey without a fingerprint, face or PIN got in")
	}
	if code, a := back.taps(key); code != 200 || !back.in() {
		t.Fatalf("the right passkey: %d %v", code, a)
	}
	// A copied session is ended by signing out everywhere.
	copy := back.copiedAway()
	if !copy.in() {
		t.Fatal("the copy does not work at all")
	}
	ada.must("/people/ada/signout")
	if copy.in() || back.in() {
		t.Error("still in after signing out everywhere")
	}
	log := r.accountEvents()
	for _, s := range []string{"opened https://" + siteName, "made an invite", "ada joined with an invite and a passkey"} {
		if !strings.Contains(log, s) {
			t.Errorf("the record does not say %q:\n%s", s, log)
		}
	}
	for _, secret := range append(codes, strings.SplitN(link, "#", 2)[1]) {
		if strings.Contains(log, secret) {
			t.Error("a secret is in the record")
		}
	}
}

// The first person at a new public site: from nothing to signed in as the owner, with
// every way to break off in between, and never a page that only asks for a passkey.
func TestTheFirstOwnerOfAPublicSiteHasNoDeadEnd(t *testing.T) {
	r := newFresh(t)
	f := r.front()
	if out, err := r.cli("claim"); err == nil || !strings.Contains(out, "address") {
		t.Fatalf("a link without an address: %v %s", err, out)
	}
	r.cliOK("site", "https://"+siteName, "--open")
	link := func() string { return regexp.MustCompile(`https://\S+/join#\S+`).FindString(r.cliOK("claim")) }
	atStart := func(p *person, when string) {
		t.Helper()
		page := p.get("/login")
		if strings.Contains(page, `data-pass="in"`) || !strings.Contains(page, "zmora claim") || !strings.Contains(page, `action="/join"`) {
			t.Fatalf("%s: the page does not lead on: %s", when, words(page))
		}
	}
	x := f.visitor("203.0.113.1")
	atStart(x, "before anything")
	if code, a := x.json("/pass/new", "name", "Ada"); code != 401 {
		t.Fatalf("a passkey before there is an account: %d %v", code, a)
	}

	// A lost link: the next one replaces it.
	old, now := link(), link()
	if code, body := x.post("/join", url.Values{"invite": {old}}); code != 403 || !strings.Contains(body, `href="/login"`) {
		t.Fatalf("an old link: %d", code)
	}
	atStart(x, "after a link that does not work")

	// Broken off before the passkey: nobody is here, and the link is whole.
	if got := x.must("/join", "invite", now); !strings.Contains(got, `data-pass="new"`) {
		t.Fatalf("no step to make a passkey: %s", words(got))
	}
	if code, _ := x.json("/pass/new", "name", "Ada"); code != 200 {
		t.Fatal(code)
	}
	atStart(x, "after breaking off")
	if n := len(r.people()); n != 0 {
		t.Fatalf("breaking off left %d people", n)
	}

	// The same link in another browser, pasted into the page: account, passkey, codes, in.
	y := f.visitor("203.0.113.2")
	y.must("/join", "invite", now)
	k := softkey.New(-7)
	code, a := y.makes(k, "Ada")
	wants(t, "the passkey", code, 200, a)
	y.must("/codes")
	if ps := r.people(); len(ps) != 1 || ps[0] != "ada owner" || !y.in() || !strings.Contains(y.get("/access"), siteName) {
		t.Fatalf("not in as the owner: %v", ps)
	}

	// From now on it is an ordinary site.
	if page := x.get("/login"); !strings.Contains(page, `data-pass="in"`) || !strings.Contains(page, `href="/join"`) || strings.Contains(page, "zmora claim") {
		t.Errorf("a site with an owner still offers itself: %s", words(page))
	}
	if code, _ := x.post("/join", url.Values{"invite": {now}}); code != 403 {
		t.Errorf("the link works twice: %d", code)
	}
	if out, err := r.cli("claim"); err == nil || !strings.Contains(out, "invite --for ada") {
		t.Errorf("a second owner by claim: %v %s", err, out)
	}
	z := f.visitor("203.0.113.3")
	if code, _ := z.taps(k); code != 200 || !z.in() {
		t.Errorf("the owner cannot come back: %d", code)
	}
}

func (r *rig) people() (out []string) {
	var cfg struct {
		People []struct {
			Name  string `json:"name"`
			Owner bool   `json:"owner"`
		} `json:"people"`
	}
	b, _ := os.ReadFile(r.data + "/config.json")
	json.Unmarshal(b, &cfg)
	for _, p := range cfg.People {
		out = append(out, p.Name+map[bool]string{true: " owner"}[p.Owner])
	}
	return out
}

// Somebody who only ever signed in at home opens the site with a link for themselves:
// no code, no token and no passkey made at home first.
func TestALinkForAnOwnerIsEnoughToOpenTheSite(t *testing.T) {
	r := newFresh(t)
	f := r.front()
	lan := r.signIn()
	who := strings.TrimSuffix(r.people()[0], " owner")
	lan.must("/people", "name", "Ben")
	r.cliOK("site", "https://"+siteName)
	ben := r.invite("--for", "ben")
	if out, err := r.cli("site", "--open"); err == nil || !strings.Contains(out, "zmora invite --for "+who) {
		t.Fatalf("a link for somebody who is no owner opened it, or it does not say what to do: %v %s", err, out)
	}
	r.invite("--for", who)
	id := regexp.MustCompile(`(?m)^(\S+)\s+open.*` + who).FindStringSubmatch(r.cliOK("invite", "list"))
	if id == nil {
		t.Fatal(r.cliOK("invite", "list"))
	}
	r.cliOK("invite", "revoke", id[1])
	if _, err := r.cli("site", "--open"); err == nil {
		t.Fatal("a link that was taken back opened it")
	}
	link := regexp.MustCompile(`https://\S+/join#\S+`).FindString(r.cliOK("claim"))
	r.cliOK("site", "--open")

	phone := f.visitor("203.0.113.1")
	page := phone.get("/login")
	for _, no := range []string{`name="token"`, "/login/ask", "zmora code", "zmora allow"} {
		if strings.Contains(page, no) {
			t.Errorf("the sign-in page of an open site has %q", no)
		}
	}
	if got := words(phone.must("/join", "invite", link)); !strings.Contains(got, "Make your passkey") {
		t.Errorf("a first passkey is called something else: %s", got)
	}
	k := softkey.New(-7)
	code, x := phone.makes(k, "")
	wants(t, "the passkey", code, 200, x)
	phone.must("/codes")
	if !phone.in() || !strings.Contains(phone.get("/access"), siteName) {
		t.Fatal("the owner is not in, or no longer an owner")
	}
	u, _ := url.Parse(phone.base)
	var names []string
	for _, c := range phone.c.Jar.Cookies(u) {
		names = append(names, c.Name)
	}
	if !strings.Contains(" "+strings.Join(names, " ")+" ", " __Host-zmora ") {
		t.Errorf("another site of the same domain could set the session: %v", names)
	}
	if code, _ := f.visitor("203.0.113.2").post("/join", url.Values{"invite": {link}}); code != 403 {
		t.Errorf("the link works twice: %d", code)
	}
	if code, _ := f.visitor("203.0.113.3").post("/join", url.Values{"invite": {ben}}); code != 200 {
		t.Errorf("the link of ben: %d", code)
	}
	// Behind the proxy the page is encrypted, though the request to this machine is not.
	leads := make(chan string, 1)
	ntfy := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, q *http.Request) {
		var x struct{ Click string }
		json.NewDecoder(q.Body).Decode(&x)
		leads <- x.Click
	}))
	defer ntfy.Close()
	code, body := phone.post("/phone/ntfy", url.Values{"address": {ntfy.URL + "/zmora-topic"}})
	wants(t, "ntfy", code, 200, words(body))
	if got := <-leads; !strings.HasPrefix(got, "https://"+siteName) {
		t.Errorf("a notice leads to %q", got)
	}
}

func TestWhatAnOpenSiteTellsStrangers(t *testing.T) {
	_, f, ada, _, _ := openSite(t)
	x := f.visitor("203.0.113.50")
	if code, _ := x.page("/phone/ca.crt"); code == 200 {
		t.Error("the certificate of the home network is public")
	}
	if res, err := x.c.Get(x.base + "/sw.js"); err != nil || !strings.Contains(res.Header.Get("Cache-Control"), "private") {
		t.Errorf("a proxy may keep the app's worker: %v %v", res, err)
	}
	for _, p := range []*person{x, ada} {
		res, err := p.c.Get(p.base + "/login")
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		for h, want := range map[string]string{"Strict-Transport-Security": "max-age=", "Cache-Control": "no-transform", "X-Robots-Tag": "noindex",
			"Cross-Origin-Opener-Policy": "same-origin", "Content-Security-Policy": "frame-ancestors 'none'", "X-Content-Type-Options": "nosniff"} {
			if got := res.Header.Get(h); !strings.Contains(got, want) {
				t.Errorf("%s is %q", h, got)
			}
		}
	}
}

// aged makes the session of this browser as old as if it had begun that long ago.
func (p *person) aged(d time.Duration) {
	p.r.t.Helper()
	u, _ := url.Parse(p.base)
	key, _ := os.ReadFile(p.r.data + "/session-key")
	var cfg struct {
		People []struct {
			Name      string `json:"name"`
			TokenHash string `json:"token_hash"`
		} `json:"people"`
	}
	b, _ := os.ReadFile(p.r.data + "/config.json")
	json.Unmarshal(b, &cfg)
	for _, c := range p.c.Jar.Cookies(u) {
		part := strings.Split(c.Value, ".")
		if len(part) != 4 {
			continue
		}
		sign := func(at string) string {
			hash := ""
			for _, x := range cfg.People {
				if x.Name == part[0] {
					hash = x.TokenHash
				}
			}
			m := hmac.New(sha256.New, []byte(strings.TrimSpace(string(key))))
			fmt.Fprintf(m, "web session\n%s\n%s\n%s\n%s", part[0], hash, part[1], at)
			return hex.EncodeToString(m.Sum(nil))
		}
		if sign(part[2]) != part[3] {
			p.r.t.Fatal("this is not how a session is signed")
		}
		at := strconv.FormatInt(time.Now().Add(-d).UnixNano(), 10)
		p.c.Jar.SetCookies(u, []*http.Cookie{{Name: c.Name, Path: "/", Secure: true, Value: part[0] + "." + part[1] + "." + at + "." + sign(at)}})
		return
	}
	p.r.t.Fatal("no session")
}

func TestChangingWhoGetsInTakesThePasskeyAgain(t *testing.T) {
	r, f, ada, key, _ := openSite(t)
	f.visitor("203.0.113.5").joins(r.invite(), "Ben")
	ada.aged(16 * time.Minute)
	if !ada.in() {
		t.Fatal("out after 16 minutes")
	}
	before := r.accountEvents()
	for path, v := range map[string]url.Values{
		"/access/invites":              {"days": {"7"}},
		"/access/site":                 {"address": {"https://" + siteName}},
		"/access/services/google":      {"id": {"x"}, "secret": {"y"}},
		"/me/codes":                    {},
		"/me/passkeys/" + "abc/remove": {},
		"/keys":                        {"name": {"robot"}},
		"/people/ben/remove":           {},
	} {
		if _, page := ada.post(path, v); !strings.Contains(page, "Is it you?") {
			t.Errorf("%s did not ask for the passkey: %s", path, words(page))
		}
	}
	if code, _ := ada.makes(softkey.New(-7), ""); code == 200 {
		t.Error("another passkey was made")
	}
	if now := r.accountEvents(); now != before || !strings.Contains(r.cliOK("site"), "open") {
		t.Errorf("something changed:\n%s", now)
	}
	if b, _ := os.ReadFile(r.data + "/config.json"); !strings.Contains(string(b), `"ben"`) {
		t.Error("ben is gone")
	}
	if n, x := ada.taps(key); n != 200 {
		t.Fatal(n, x)
	}
	if linkRE.FindString(html.UnescapeString(ada.must("/access/invites", "days", "7"))) == "" {
		t.Error("no invite after showing the passkey")
	}
	ada.aged(31 * 24 * time.Hour)
	if ada.in() {
		t.Error("in after 31 days")
	}
}

func TestTheSiteCommandSaysWhatIsSetNow(t *testing.T) {
	r, _, _, _, _ := openSite(t)
	for _, c := range [][2]string{
		{"--close", "https://" + siteName + ", only for devices on your network."},
		{"--open", "https://" + siteName + ", open to the internet. People sign in only with a passkey."},
		{"none", "No address is set, so passkeys and invites are off."},
	} {
		if out := strings.TrimSpace(r.cliOK("site", c[0])); out != c[1] {
			t.Errorf("site %s: %s", c[0], out)
		}
		if out := strings.TrimSpace(r.cliOK("site")); out != c[1] {
			t.Errorf("site, after %s: %s", c[0], out)
		}
	}
}

// keeps answers the last question of the site as a browser does, or wrongly.
func (p *person) keeps(k *softkey.Key, challenge []byte, origin string) (int, map[string]any) {
	return p.json("/pass/keep", "client", webauthn.B64.EncodeToString(softkey.Client("webauthn.create", challenge, origin)), "att", webauthn.B64.EncodeToString(k.Create(siteName)))
}

func TestAnInviteIsSpentOnlyByAPasskey(t *testing.T) {
	r, f, _, _ := withServices(t)
	link := r.invite("--with", "apple")
	bea := mock.Person{ID: "bea", Email: "bea@example.com", Name: "Bea", Verified: true}
	open := func(after string) {
		t.Helper()
		b, err := os.ReadFile(r.data + "/accounts.json")
		var a struct {
			Invites  []struct{ Kind, Used string }
			Accounts []struct{ Person string }
		}
		if err != nil || json.Unmarshal(b, &a) != nil || len(a.Invites) != 2 {
			t.Fatalf("after %s: %v %s", after, err, b)
		}
		if i := a.Invites[1]; i.Kind != "apple" || i.Used != "" || len(a.Accounts) != 1 {
			t.Fatalf("after %s: the invite is used (%q) or an account is there: %v", after, i.Used, a.Accounts)
		}
		if c, _ := os.ReadFile(r.data + "/config.json"); strings.Contains(strings.ToLower(string(c)), `"bea"`) {
			t.Fatalf("after %s: there is a person without a passkey", after)
		}
	}
	comes := func(ip string) *person {
		t.Helper()
		p := f.visitor(ip)
		p.must("/join", "invite", link)
		if code, page := p.says("apple", "join"); code != 200 || !strings.Contains(page, `data-pass="new"`) {
			t.Fatalf("saying who: %d %s", code, words(page))
		}
		return p
	}
	// Apps that show a preview of a link fetch it before the person does.
	for _, agent := range []string{"Discordbot/2.0", "facebookexternalhit/1.1 Facebot Twitterbot/1.0"} {
		req, _ := http.NewRequest("GET", strings.Split(link, "#")[0], nil)
		req.Header.Set("User-Agent", agent)
		if code, page := f.visitor("203.0.113.60").do(req); code != 200 || !strings.Contains(page, "You are invited") {
			t.Errorf("a preview for %s: %d", agent, code)
		}
	}
	open("previews")
	fakes.Is("apple", bea)
	comes("203.0.113.61")
	open("leaving when the service had said who it is")
	p := comes("203.0.113.62")
	code, x := p.json("/pass/new", "name", "Bea")
	wants(t, "asking for a passkey", code, 200, x)
	open("leaving when the passkey was asked for")
	// The browser's answer is wrong, then the same one again, then for another site.
	k := softkey.New(-7)
	for what, y := range map[string][2]string{"a wrong question": {"no", p.base}, "another site": {"", "https://evil.example.com"}} {
		_, x := p.json("/pass/new", "name", "Bea")
		q := challengeOf(x)
		if y[0] != "" {
			q = []byte(y[0])
		}
		if code, x := p.keeps(k, q, y[1]); code != 403 {
			t.Errorf("%s: %d %v", what, code, x)
		}
		if code, _ := p.keeps(k, challengeOf(x), p.base); code != 409 {
			t.Errorf("%s: the question could be answered twice: %d", what, code)
		}
		open(what)
	}
	// Whoever was half way is out after a restart; the link is not.
	kill9(r.daemon)
	r.startReal()
	if code, _ := p.makes(softkey.New(-7), "Bea"); code != 401 {
		t.Errorf("half an enrolment outlived a restart: %d", code)
	}
	open("kill -9 half way")
	// Another device, the same link and the same Apple account.
	p, late := comes("203.0.113.63"), comes("203.0.113.64")
	if code, x := p.makes(k, "Bea"); code != 200 || !p.in() {
		t.Fatalf("the link after all that: %d %v", code, x)
	}
	if code, x := late.makes(softkey.New(-7), "Bea2"); code != 409 || late.in() {
		t.Errorf("used once more: %d %v", code, x)
	}
	if code, _ := f.visitor("203.0.113.65").post("/join", url.Values{"invite": {link}}); code != 403 {
		t.Errorf("the spent link opens: %d", code)
	}
	// One that runs out half way does not work any more.
	fakes.Is("apple", mock.Person{ID: "cy", Email: "cy@example.com", Verified: true})
	link = r.invite("--with", "apple")
	kill9(r.daemon)
	b, _ := os.ReadFile(r.data + "/accounts.json")
	i := strings.LastIndex(string(b), `"ends"`)
	soon := regexp.MustCompile(`^"ends":\s*"[^"]*`).ReplaceAllString(string(b[i:]), `"ends":"`+time.Now().Add(6*time.Second).UTC().Format(time.RFC3339Nano))
	os.WriteFile(r.data+"/accounts.json", append(b[:i:i], soon...), 0o600)
	r.startReal()
	p = comes("203.0.113.66")
	time.Sleep(6 * time.Second)
	if code, x := p.makes(softkey.New(-7), "Cy"); code != 409 || p.in() {
		t.Errorf("after it ran out: %d %v", code, x)
	}
}

func TestAnAccountHangsOnTheServicesIDNotOnAnAddress(t *testing.T) {
	r, f, _, _ := withServices(t)
	const hidden = "k2x7@" + "privaterelay.appleid.com"
	n := 0
	from := func() *person { n++; return f.visitor("198.51.100." + strconv.Itoa(70+n)) }
	joins := func(kind string, who mock.Person, name string) *person {
		t.Helper()
		fakes.Is(kind, who)
		p := from()
		p.must("/join", "invite", r.invite())
		p.says(kind, "join")
		if code, x := p.makes(softkey.New(-7), name); code != 200 || !p.in() {
			t.Fatalf("%s: %d %v", name, code, x)
		}
		return p
	}
	found := func(kind string, who mock.Person) string {
		fakes.Is(kind, who)
		p := from()
		_, page := p.says(kind, "back")
		if p.in() {
			t.Fatal("a service let somebody in")
		}
		if m := regexp.MustCompile(`Hello (\S+)`).FindStringSubmatch(words(page)); m != nil {
			return m[1]
		}
		return ""
	}
	fay := joins("apple", mock.Person{ID: "001.fay", Email: hidden, Verified: true, Private: true}, "fay")
	if page := words(fay.get("/me")); !strings.Contains(page, "hidden by Apple") || !strings.Contains(page, hidden) {
		t.Error("the page does not say that the address is not the real one: " + page)
	}
	for what, x := range map[string]struct {
		kind string
		who  mock.Person
		want string
	}{
		"the same ID, another address":           {"apple", mock.Person{ID: "001.fay", Email: "fay@example.com", Verified: true}, "fay"},
		"the same ID, no address":                {"apple", mock.Person{ID: "001.fay"}, "fay"},
		"the same address, another ID":           {"apple", mock.Person{ID: "002.eve", Email: hidden, Verified: true, Private: true}, ""},
		"the same address from another service":  {"google", mock.Person{ID: "9", Email: hidden, Verified: true}, ""},
		"the same ID from another service":       {"google", mock.Person{ID: "001.fay", Email: "fay@example.com", Verified: true}, ""},
		"the ID in other letters":                {"apple", mock.Person{ID: "001.FAY", Email: hidden, Verified: true, Private: true}, ""},
		"her address as the name of the service": {"apple", mock.Person{ID: hidden, Email: hidden, Verified: true}, ""},
	} {
		if got := found(x.kind, x.who); got != x.want {
			t.Errorf("%s: found %q, not %q", what, got, x.want)
		}
	}
	// Two people may have one address. They stay two.
	joins("google", mock.Person{ID: "g-1", Email: "shared@example.com", Verified: true}, "gil")
	joins("google", mock.Person{ID: "g-2", Email: "shared@example.com", Verified: true}, "hal")
	for id, want := range map[string]string{"g-1": "gil", "g-2": "hal"} {
		if got := found("google", mock.Person{ID: id, Email: "shared@example.com", Verified: true}); got != want {
			t.Errorf("%s is %q, not %q", id, got, want)
		}
	}
	// An invite for an address: a hidden one proves nothing, however it is marked.
	if out, err := r.cli("invite", "--email", hidden); err == nil {
		t.Errorf("an invite for a hidden address: %s", out)
	}
	link := r.invite("--email", "ivy@example.com")
	fakes.Is("apple", mock.Person{ID: "003.ivy", Email: hidden, Verified: true})
	p := from()
	p.must("/join", "invite", link)
	if _, page := p.says("apple", "join"); !strings.Contains(words(page), "hidden by Apple") {
		t.Error("not told why: " + words(page))
	}
	if code, x := p.makes(softkey.New(-7), "ivy"); code != 409 {
		t.Errorf("in with a hidden address: %d %v", code, x)
	}
	// The same link still works with a service that confirms the address, and later
	// that address may change.
	fakes.Is("discord", mock.Person{ID: "77", Email: "ivy@example.com", Verified: true})
	p.says("discord", "join")
	if code, x := p.makes(softkey.New(-7), "ivy"); code != 200 {
		t.Fatalf("with the address: %d %v", code, x)
	}
	if got := found("discord", mock.Person{ID: "77", Email: "new@example.com", Verified: true}); got != "ivy" {
		t.Errorf("after her address changed she is %q", got)
	}
}

func TestOfTwoBrowsersWithOneInviteOneGetsIn(t *testing.T) {
	r, f, _, _, _ := openSite(t)
	link := r.invite()
	var wg sync.WaitGroup
	var mu sync.Mutex
	in := 0
	var all []*person
	for i := range 6 {
		p := f.visitor("198.51.100." + string(rune('1'+i)))
		p.must("/join", "invite", link)
		all = append(all, p)
	}
	for i, p := range all {
		wg.Add(1)
		go func() {
			defer wg.Done()
			code, _ := p.makes(softkey.New(-7), "Guest"+string(rune('a'+i)))
			mu.Lock()
			defer mu.Unlock()
			if code == 200 {
				in++
			}
		}()
	}
	wg.Wait()
	if in != 1 {
		t.Fatalf("%d got in with one invite", in)
	}
	if n := strings.Count(r.accountEvents(), "joined with an invite"); n != 2 {
		t.Errorf("%d people joined", n)
	}
}

func TestInvitesAreForOwnersAndCanBeTakenBack(t *testing.T) {
	r, f, ada, _, _ := openSite(t)
	page := ada.must("/access/invites", "owner", "false", "days", "7")
	link := linkRE.FindString(html.UnescapeString(page))
	if link == "" {
		t.Fatal("no link: " + words(page))
	}
	if strings.Contains(ada.get("/access"), link) {
		t.Error("the link is shown a second time")
	}
	ben := f.visitor("203.0.113.5")
	ben.joins(link, "Ben")
	if code, _ := ben.page("/access"); code != 403 {
		t.Errorf("somebody who is no owner sees who can come in: %d", code)
	}
	for _, path := range []string{"/access/invites", "/access/site", "/access/services/google"} {
		if code, _ := ben.post(path, url.Values{"days": {"1"}, "address": {""}}); code != 403 && code != 409 {
			t.Errorf("%s by somebody who is no owner: %d", path, code)
		}
	}
	if !strings.Contains(r.cliOK("site"), "https://"+siteName) {
		t.Error("ben changed the site")
	}
	if n := strings.Count(r.accountEvents(), "made an invite"); n != 2 {
		t.Errorf("%d invites", n)
	}

	gone := r.invite("--owner")
	id := regexp.MustCompile(`(?m)^(\S+)\s+open`).FindStringSubmatch(r.cliOK("invite", "list"))
	if id == nil {
		t.Fatal("no open invite: " + r.cliOK("invite", "list"))
	}
	early := f.visitor("203.0.113.6")
	early.must("/join", "invite", gone)
	ada.must("/access/invites/" + id[1] + "/revoke")
	if code, _ := early.makes(softkey.New(-7), "Early"); code != 409 || early.in() {
		t.Errorf("an invite that was taken back: %d", code)
	}
	if code, _ := early.post("/join", url.Values{"invite": {gone}}); code != 403 {
		t.Errorf("a link that was taken back: %d", code)
	}
	if out, err := r.cli("invite", "--with", "google"); err == nil {
		t.Errorf("an invite for a service that is not set up: %s", out)
	}
}

func TestOnTheOwnNetworkATokenLeadsToAPasskey(t *testing.T) {
	r := newFresh(t)
	f := r.front()
	lan := r.signIn()
	lan.must("/access/site", "address", siteName, "open", "0")
	if !strings.Contains(lan.get("/access"), "https://"+siteName) {
		t.Fatal("the address was not kept")
	}
	if _, err := r.cli("site", "--open"); err == nil {
		t.Fatal("it opened, and nobody could have come in")
	}
	// A closed site is not for the internet.
	if code, _ := f.visitor("203.0.113.1").page("/login"); code != 403 {
		t.Errorf("a visitor from the internet at a closed site: %d", code)
	}
	home := f.visitor("10.0.0.7")
	if code, _ := home.post("/login", url.Values{"token": {webToken(r)}}); code != 200 {
		t.Fatalf("the token at home: %d", code)
	}
	if page := home.get("/"); !strings.Contains(page, `data-pass="new"`) {
		t.Fatal("it is not asked to make a passkey: " + words(page))
	}
	if code, _ := home.post("/access/site", url.Values{"address": {""}}); code != 403 {
		t.Errorf("something else was done before the passkey: %d", code)
	}
	k := softkey.New(-8)
	code, x := home.makes(k, "")
	wants(t, "the passkey", code, 200, x)
	home.must("/codes")
	if !home.in() {
		t.Fatal("not in after making the passkey")
	}
	begun := f.visitor("10.0.0.8")
	begun.post("/login", url.Values{"token": {webToken(r)}})
	if code, a := begun.json("/pass/new"); code != 200 {
		t.Fatalf("a token session at home cannot make a passkey: %d %v", code, a)
	}
	home.must("/access/site", "address", siteName, "open", "1")
	if !home.in() {
		t.Error("the passkey stopped working when the site opened")
	}
	if code, a := begun.json("/pass/new"); code != 401 {
		t.Errorf("a session begun with a token goes on after the site opened: %d %v", code, a)
	}
	if code, _ := r.stranger().post("/login", url.Values{"token": {webToken(r)}}); code == 200 {
		t.Error("the token still signs in on an open site")
	}
	if n, x := f.visitor("203.0.113.8").taps(k); n != 200 {
		t.Errorf("the passkey from outside: %d %v", n, x)
	}
	// A proxy that does not say who it speaks for makes everybody look local.
	if code, _ := f.visitor("nobody says").page("/login"); code < 400 {
		t.Errorf("a proxy that hides its visitor: %d", code)
	}
}

func TestGettingBackInWithoutThePasskey(t *testing.T) {
	r, f, ada, old, codes := openSite(t)
	lost := f.visitor("203.0.113.20")
	if code, _ := lost.post("/recover", url.Values{"code": {"AAAA-AAAA-AAAA-AAAA"}}); code != 403 {
		t.Errorf("a made-up recovery code: %d", code)
	}
	lost.must("/recover", "code", strings.ToLower(strings.ReplaceAll(codes[0], "-", " ")))
	if lost.in() {
		t.Fatal("a recovery code alone let somebody in")
	}
	k := softkey.New(-257)
	code, x := lost.makes(k, "")
	wants(t, "a new passkey", code, 200, x)
	if !lost.in() || ada.in() {
		t.Errorf("the new one in: %v; the old device still in: %v", lost.in(), ada.in())
	}
	if code, _ := f.visitor("203.0.113.21").post("/recover", url.Values{"code": {codes[0]}}); code != 403 {
		t.Errorf("a recovery code worked twice: %d", code)
	}
	if n, x := ada.taps(old); n != 200 {
		t.Fatalf("the old passkey: %d %v", n, x)
	}
	// Removing the lost one ends it at once.
	ada.must("/me/passkeys/" + webauthn.B64.EncodeToString(k.ID) + "/remove")
	if lost.in() {
		t.Error("the removed device is still in")
	}
	if n, _ := lost.taps(k); n != 403 {
		t.Errorf("the removed passkey: %d", n)
	}
	if code, _ := ada.post("/me/passkeys/"+webauthn.B64.EncodeToString(old.ID)+"/remove", nil); code != 409 {
		t.Errorf("the last passkey was removed: %d", code)
	}
	// New codes end the old ones.
	if fresh := recoveryRE.FindAllString(words(ada.must("/me/codes")), -1); len(fresh) != 10 || fresh[0] == codes[1] {
		t.Errorf("%d new codes", len(fresh))
	}
	if code, _ := f.visitor("203.0.113.22").post("/recover", url.Values{"code": {codes[1]}}); code != 403 {
		t.Errorf("an old recovery code after new ones: %d", code)
	}
	// An owner can help, and the person is told.
	helped := f.visitor("203.0.113.23")
	helped.must("/join", "invite", r.invite("--for", "ada"))
	if n, x := helped.makes(softkey.New(-7), ""); n != 200 || !helped.in() {
		t.Errorf("a link for a new passkey: %d %v", n, x)
	}
	if ada.in() {
		t.Error("the old device is in after an owner gave the account a new passkey")
	}
	r.until(5*time.Second, "a notice", func() bool {
		b, _ := os.ReadFile(r.dir() + "/notes")
		return strings.Contains(string(b), "recovery code")
	})
}

// The services, against a stand-in.

var (
	fakes    *mock.Service
	fakesBin string
	fakesKey string
	fakesOne sync.Once
)

// withServices is an open site that asks the stand-in instead of Apple, Google and
// Discord. That is fixed when the program is built; nothing can switch it on later.
func withServices(t *testing.T) (r *rig, f *front, ada *person, key *softkey.Key) {
	fakesOne.Do(func() {
		fakes = mock.New("zmora-client", "the-secret")
		srv := httptest.NewServer(fakes)
		fakes.Base = srv.URL
		k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		der, _ := x509.MarshalPKCS8PrivateKey(k)
		fakes.AppleKey, fakesKey = &k.PublicKey, string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
		fakesBin = filepath.Join(filepath.Dir(bin), "zmora-services")
		if out, err := exec.Command("go", "build", "-ldflags", "-X zmora/internal/sso.testBase="+srv.URL, "-o", fakesBin, ".").CombinedOutput(); err != nil {
			panic(string(out))
		}
	})
	r = newRig(t)
	r.bin = fakesBin
	os.WriteFile(r.dir()+"/notify", []byte("#!/bin/sh\ncat >> "+r.dir()+"/notes\n"), 0o755)
	r.startReal()
	f = r.front()
	r.cliOK("site", "https://"+siteName, "--open")
	ada = f.visitor("203.0.113.1")
	key, _ = ada.joins(r.invite(), "Ada")
	ada.must("/access/services/apple", "id", "zmora-client", "team", "TEAM123456", "key_id", "KEY1234567", "secret", fakesKey)
	for _, k := range []string{"google", "discord"} {
		ada.must("/access/services/"+k, "id", "zmora-client", "secret", "the-secret")
	}
	return
}

var fieldRE = regexp.MustCompile(`name="([^"]+)" value="([^"]*)"`)

// says goes to a service and comes back. Apple sends people back with a form on its
// own page, so that request comes from another site.
func (p *person) says(kind, why string) (int, string) {
	p.r.t.Helper()
	code, page := p.page("/sso/" + kind + "?for=" + why)
	if kind != "apple" || !strings.Contains(page, "document.forms[0].submit()") {
		return code, page
	}
	return p.do(p.apple(page))
}

func (p *person) apple(page string) *http.Request {
	v := url.Values{}
	for _, m := range fieldRE.FindAllStringSubmatch(page, -1) {
		v.Set(m[1], html.UnescapeString(m[2]))
	}
	req, _ := http.NewRequest("POST", p.base+"/sso/apple/back", strings.NewReader(v.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", fakes.Base)
	return req
}

func TestAServiceSaysWhoSomebodyIsAndNothingMore(t *testing.T) {
	r, f, ada, _ := withServices(t)
	b, _ := os.ReadFile(r.data + "/config.json")
	if strings.Contains(string(b), "the-secret") || strings.Contains(string(b), "PRIVATE KEY") {
		t.Error("a secret of a service is in the settings")
	}
	if page := ada.get("/access"); strings.Contains(page, "the-secret") || strings.Contains(page, "PRIVATE KEY") {
		t.Error("a secret of a service is shown")
	}
	if p := f.visitor("203.0.113.30").get("/recover"); strings.Index(p, "Apple") < 0 || strings.Index(p, "Apple") > strings.Index(p, "Discord") {
		t.Error("Apple is not first")
	}
	for i, kind := range []string{"apple", "discord", "google"} {
		t.Run(kind, func(t *testing.T) {
			ip := "198.51.100." + string(rune('1'+i))
			who := mock.Person{ID: kind + "-1", Email: kind + "@example.com", Name: "Cleo", Verified: true}
			// No account and no invite: nothing.
			fakes.Is(kind, who)
			x := f.visitor(ip)
			if code, page := x.says(kind, "back"); code != 403 || !strings.Contains(words(page), "need an invite") || x.in() {
				t.Fatalf("a stranger: %d %s", code, words(page))
			}
			link := r.invite("--with", kind, "--email", who.Email)
			// The invite is for one person.
			for what, bad := range map[string]mock.Person{
				"somebody else":          {ID: "other", Email: "other@example.com", Verified: true},
				"an address not checked": {ID: "other", Email: who.Email},
			} {
				fakes.Is(kind, bad)
				p := f.visitor(ip)
				p.must("/join", "invite", link)
				if code, a := p.makes(softkey.New(-7), "Bad"); code != 409 {
					t.Errorf("without saying who: %d %v", code, a)
				}
				p.says(kind, "join")
				if code, a := p.makes(softkey.New(-7), "Bad"); code != 409 || p.in() {
					t.Errorf("%s: %d %v", what, code, a)
				}
			}
			fakes.Is(kind, who)
			p := f.visitor(ip)
			p.must("/join", "invite", link)
			if code, page := p.says(kind, "join"); code != 200 || !strings.Contains(page, `data-pass="new"`) {
				t.Fatalf("the right person: %d %s", code, words(page))
			}
			if p.in() {
				t.Fatal("in without a passkey")
			}
			k := softkey.New(-7)
			code, a := p.makes(k, "cleo-"+kind)
			wants(t, "joining", code, 200, a)
			if !p.in() {
				t.Fatal("not in")
			}
			// Later the service alone does not sign in: it starts a day of waiting.
			away := f.visitor(ip)
			if code, page := away.says(kind, "back"); code != 200 || away.in() {
				t.Fatalf("the service alone: %d, in %v: %s", code, away.in(), words(page))
			}
			if code, _ := away.makes(softkey.New(-7), ""); code != 401 {
				t.Errorf("the service alone made a passkey: %d", code)
			}
			away.must("/recover/reset")
			away.post("/recover/go", nil)
			if code, _ := away.makes(softkey.New(-7), ""); code != 401 || away.in() {
				t.Errorf("without waiting: %d", code)
			}
			if !strings.Contains(words(p.get("/me")), "asked to replace your passkeys") {
				t.Error("the person is not told")
			}
			if n, _ := p.taps(k); n != 200 {
				t.Error("cannot sign in while somebody waits")
			}
			if page := away.get("/recover"); strings.Contains(words(page), "Come back tomorrow") {
				t.Error("signing in with the passkey did not stop the request")
			}
		})
	}
}

func TestAnAnswerOfAServiceIsForOneBrowserOnce(t *testing.T) {
	r, f, _, _ := withServices(t)
	fakes.Is("apple", mock.Person{ID: "eve", Email: "eve@example.com", Verified: true})
	eve, ann := f.visitor("203.0.113.40"), f.visitor("203.0.113.41")
	link := r.invite()
	eve.must("/join", "invite", link)
	_, page := eve.page("/sso/apple?for=join")
	// Eve sends her answer to Ann's browser, to have Ann's account linked to hers.
	ann.must("/join", "invite", link)
	ann.page("/sso/apple?for=join")
	if code, page := ann.do(ann.apple(page)); code == 200 {
		t.Errorf("somebody else's answer was taken: %s", words(page))
	}
	if code, page := eve.do(eve.apple(page)); code != 200 {
		t.Fatalf("her own: %d %s", code, words(page))
	}
	if code, _ := eve.do(eve.apple(page)); code != 403 {
		t.Errorf("the same answer twice: %d", code)
	}
}

func TestReplacingAPasskeyWithAServiceTakesADay(t *testing.T) {
	r, f, _, _ := withServices(t)
	who := mock.Person{ID: "dan", Email: "dan@example.com", Verified: true}
	fakes.Is("google", who)
	dan := f.visitor("203.0.113.50")
	dan.must("/join", "invite", r.invite())
	dan.says("google", "join")
	if n, x := dan.makes(softkey.New(-7), "Dan"); n != 200 {
		t.Fatal(n, x)
	}
	away := f.visitor("203.0.113.51")
	away.says("google", "back")
	away.must("/recover/reset")
	wait := func(d time.Duration) {
		kill9(r.daemon)
		b, _ := os.ReadFile(r.data + "/accounts.json")
		b = regexp.MustCompile(`("reset":\s*\{[^}]*"at":\s*")[^"]*`).ReplaceAll(b, []byte("${1}"+time.Now().Add(-d).UTC().Format(time.RFC3339Nano)))
		os.WriteFile(r.data+"/accounts.json", b, 0o600)
		r.startReal()
	}
	wait(23 * time.Hour)
	away.post("/recover/go", nil)
	if n, _ := away.makes(softkey.New(-7), ""); n != 401 {
		t.Errorf("after 23 hours: %d", n)
	}
	wait(25 * time.Hour)
	other := f.visitor("203.0.113.52")
	other.post("/recover/go", nil)
	if n, _ := other.makes(softkey.New(-7), ""); n != 401 {
		t.Errorf("another browser: %d", n)
	}
	away.must("/recover/go")
	if n, x := away.makes(softkey.New(-7), ""); n != 200 || !away.in() || dan.in() {
		t.Errorf("after a day: %d %v; in %v; the old device in %v", n, x, away.in(), dan.in())
	}
}
