package daemon

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"zmora/internal/core"
	"zmora/internal/model"
)

// The web UI is rendered here. It keeps only the sessions that were signed out
// and, in memory, wrong tokens. It is for the local network and Tailscale: other
// addresses are refused, whatever it listens on.

// Visible makes characters that could disguise a payload readable: control
// characters and those that reorder or hide text.
func Visible(s string) string {
	var b strings.Builder
	for _, r := range s {
		hidden := unicode.IsControl(r) && r != '\n' && r != '\t' || unicode.Is(unicode.Cf, r) ||
			unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) || r == unicode.ReplacementChar ||
			(unicode.Is(unicode.Zs, r) && r != ' ')
		if hidden {
			fmt.Fprintf(&b, "‹U+%04X›", r)
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// field is one input of a call as a person sees and may edit it.
type field struct {
	Name, Text string
	Lines      int
	Editable   bool // a text whose hidden characters, if any, would not get lost
}

func fields(input json.RawMessage) []field {
	var m map[string]json.RawMessage
	if json.Unmarshal(input, &m) != nil {
		return []field{{Name: "input", Text: Visible(string(input))}}
	}
	var out []field
	for k, v := range m {
		f := field{Name: Visible(k), Text: Visible(string(v))}
		var s string
		if json.Unmarshal(v, &s) == nil {
			f.Text = Visible(s)
			f.Editable = f.Text == s && f.Name == k
		}
		f.Lines = min(20, 2+strings.Count(f.Text, "\n")+len(f.Text)/70)
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// edited returns the input with the changed fields, or nil if nothing changed.
func edited(input json.RawMessage, form url.Values) (json.RawMessage, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(input, &m); err != nil {
		return nil, err
	}
	changed := false
	for k, v := range m {
		got, ok := form["field:"+k]
		var was string
		if !ok || json.Unmarshal(v, &was) != nil {
			continue
		}
		now := strings.ReplaceAll(got[0], "\r\n", "\n") // browsers send these
		if now == was {
			continue
		}
		b, err := json.Marshal(now)
		if err != nil {
			return nil, err
		}
		m[k], changed = b, true
	}
	if !changed {
		return nil, nil
	}
	return json.Marshal(m)
}

const cookie = "zmora"

// ContentPolicy lets a page load nothing from elsewhere.
const ContentPolicy = "default-src 'none'; style-src 'self' 'unsafe-inline'; script-src 'self'; font-src 'self'; img-src 'self'; manifest-src 'self'; worker-src 'self'; connect-src 'self'; frame-src 'self' https://www.youtube-nocookie.com https://player.vimeo.com; form-action 'self'; frame-ancestors 'none'; base-uri 'none'"

type web struct {
	e      *Engine
	app    string
	token  string // of the install: opens setup while nobody exists yet
	key    string // signs sessions
	listen string
	tls    bool
	ended  *ended
	tries  tries
	phone  *Authority // makes the certificate, if this install has its own
	mux    *http.ServeMux

	api           *http.ServeMux // for programs, with a key; see public.go
	keys          *keyStore
	wrong, starts limiter // wrong keys by address, tasks started by key
	sent          once    // requests of agents that started a task
	codes         givenCodes

	doorMux *http.ServeMux // the way in with a passkey; see door.go
	doors   doors

	start startState // the guided first run; see start.go
	subs  subSignIns // subscription sign-ins under way; see claudesignin.go
}

// WebOptions is how the web UI is served.
type WebOptions struct {
	Token  string // of the install
	Key    string // signs sessions; see SessionKey
	Listen string // the address it listens on, which always works
	TLS    bool
	Phone  *Authority // if the page answers HTTPS with a certificate of this install
}

// Web serves the UI. Everybody signs in with a token of their own. Until there
// is anybody, the install's token, which only this machine's user can read,
// opens setup, and the first person becomes its owner.
func (e *Engine) Web(app string, o WebOptions) (http.Handler, error) {
	if len(o.Key) < 32 {
		return nil, errors.New("the web UI needs a session key")
	}
	x, err := loadEnded(filepath.Join(e.cfg.DataDir, "sessions.json"))
	if err != nil {
		return nil, err
	}
	s := &web{e: e, app: app, token: o.Token, key: o.Key, listen: o.Listen, tls: o.TLS, phone: o.Phone, ended: x, mux: http.NewServeMux(), keys: openKeys(e.cfg.DataDir)}
	s.routes()
	s.apiRoutes()
	s.liveRoutes()
	s.browserRoutes()
	s.phoneRoutes()
	s.letInRoutes()
	s.doorRoutes()
	s.accessRoutes()
	e.agentAt, e.workAt = s.agentFromHere, s.workFromHere
	e.agentsAll = func() []APIKey { return s.keys.list(func(k APIKey) bool { return k.Agent != nil }) }
	return s, nil
}

func tokenHash(token string) string {
	h := sha256.Sum256([]byte(strings.TrimSpace(token)))
	return hex.EncodeToString(h[:])
}

func same(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

// signIn starts a new session. It ends when the person signs out, their token
// changes, or after sessionDays.
func (s *web) signIn(w http.ResponseWriter, r *http.Request, p model.Person) {
	s.setSession(w, r, ticket{name: p.Name, id: sessionID(), issued: time.Now().UnixNano()}, p)
}

func (s *web) setSession(w http.ResponseWriter, r *http.Request, t ticket, p model.Person) {
	http.SetCookie(w, &http.Cookie{Name: s.cookieName(r), Value: s.cookieOf(t, p), Path: "/", HttpOnly: true, Secure: s.secure(r),
		SameSite: http.SameSiteStrictMode, MaxAge: sessionDays * 86400})
}

// cookieName keeps the two apart where one port answers both: a browser does not
// let a plain page replace the cookie of an encrypted one.
func (s *web) cookieName(r *http.Request) string {
	if s.atSite(r) && strings.HasPrefix(s.site().Address, "https://") {
		return "__Host-" + cookie // other sites under the same domain cannot set this one
	}
	if s.phone != nil && r.TLS != nil {
		return cookie + "-app"
	}
	return cookie
}

func (s *web) signOut(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: s.cookieName(r), Path: "/", HttpOnly: true, Secure: s.secure(r), SameSite: http.SameSiteStrictMode, MaxAge: -1})
}

// signedIn is what the log keeps of a sign-in. The session is only its number: the
// cookie also needs a signature.
type signedIn struct {
	How     string `json:"how,omitempty"`
	Device  string `json:"device,omitempty"`
	From    string `json:"from,omitempty"`
	Session string `json:"session,omitempty"`
}

// enter writes the sign-in down, then starts the session. Before anybody exists
// there is no one to write it down for.
func (s *web) enter(w http.ResponseWriter, r *http.Request, p model.Person, how string) error {
	t := ticket{name: p.Name, id: sessionID(), issued: time.Now().UnixNano()}
	if how == byPasskey {
		t.id = strongID + t.id
	}
	if p.Name != "" {
		if err := s.e.commit(core.EvSignedIn, p.Name, "", signedIn{how, deviceName(r.UserAgent()), remote(r), t.id}); err != nil {
			return err
		}
	}
	s.setSession(w, r, t, p)
	return nil
}

// who finds the signed-in person. Before anybody exists that is a Person
// without a name. On an open site only a passkey begins a session, and what was
// begun before it opened is over.
func (s *web) who(r *http.Request) (model.Person, ticket, bool) {
	c, err := r.Cookie(s.cookieName(r))
	if err != nil {
		return model.Person{}, ticket{}, false
	}
	cfg := s.e.cfg.Settings.Config()
	p, t, ok := s.read(c.Value, cfg)
	if site := cfg.Public(); ok && site.Open && !t.strong() && !s.lanAnyway(r) {
		return model.Person{}, ticket{}, false
	}
	return p, t, ok
}

// lanAnyway: the site is open, but its name leads to another machine, so nobody comes
// in from the internet by it; on the own network, at this machine's own address, a
// person gets in as before the site was open. Else they would be sent to the other
// machine, or have no way in at all, and could never move the name here.
func (s *web) lanAnyway(r *http.Request) bool {
	from, err := visitor(r)
	return err == nil && nearby(from) && !s.atSite(r) && s.site().Open && s.e.leadsSeen() == leadsElsewhere
}

func (s *web) login(w http.ResponseWriter, r *http.Request) {
	if err := s.e.closedOnly(); err != nil && !s.lanAnyway(r) {
		s.lost(w, 403, "Use your passkey", err.Error()+".")
		return
	}
	problem, code := "", 401
	if r.Method == "POST" && s.tries.limited(remote(r)) {
		problem, code = "There were too many wrong tokens from this device. Wait a minute, then try again.", 429
		w.Header().Set("Retry-After", "60")
	} else if r.Method == "POST" {
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		h := tokenHash(r.PostFormValue("token"))
		cfg := s.e.cfg.Settings.Config()
		coded, isCode := s.e.codes.use(r.PostFormValue("token"))
		if len(cfg.People) == 0 && (same(h, tokenHash(s.token)) || isCode && coded == nobody) {
			s.signIn(w, r, model.Person{})
			http.Redirect(w, r, "/setup", http.StatusSeeOther)
			return
		}
		for _, p := range cfg.People {
			if p.TokenHash != "" && same(h, p.TokenHash) || isCode && p.Name == coded {
				if err := s.enter(w, r, p, map[bool]string{true: "code", false: "token"}[isCode]); err != nil {
					problem = err.Error()
					break
				}
				http.Redirect(w, r, "/", http.StatusSeeOther)
				return
			}
		}
		if problem == "" {
			s.tries.failed(remote(r))
			problem = "That code or token does not work here. A code lasts 15 minutes."
		}
	}
	if problem == "" {
		code = 200
	}
	put(w, code, LoginPage{Shell: Shell{App: s.app, Title: "Sign in", Error: problem}, Nobody: len(s.e.cfg.Settings.Config().People) == 0})
}

// wrongHost says which name to add, and where.
func (s *web) wrongHost(w http.ResponseWriter, r *http.Request) {
	scheme, at := "http", homeAt(s.listen)
	if s.tls {
		scheme = "https"
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(403)
	renderHost(w, HostPage{Shell: Shell{App: s.app, Title: "Unknown name"}, Host: hostname(r.Host), Open: scheme + "://" + at + "/rules#names"})
}

// isPublic: the paths for programs and agents, which take a key and never a cookie.
func isPublic(p string) bool {
	return p == "/healthz" || p == "/metrics" || p == "/api" || strings.HasPrefix(p, "/api/") || p == cardPath || isOAuth(p)
}

func isOAuth(p string) bool {
	return strings.HasPrefix(p, oauthPath) || p == serverDoc || p == protectedDoc || p == protectedDoc+mcpPath
}

func (s *web) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Content-Security-Policy", ContentPolicy)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "same-origin") // with no-referrer, browsers send "Origin: null"
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("X-Robots-Tag", "noindex, nofollow")
	if strings.HasPrefix(r.URL.Path, reachPath) {
		answerReach(w, r)
		return
	}
	from, err := visitor(r)
	site, here := s.site(), s.atSite(r)
	switch {
	case err != nil:
		http.Error(w, err.Error(), 403)
		return
	case !nearby(from) && !(site.Open && here):
		http.Error(w, "local network only", 403)
		return
	case here && strings.HasPrefix(site.Address, "https://") && cameUnencrypted(r):
		if r.Method != "GET" {
			http.Error(w, "this page needs https", 403)
			return
		}
		http.Redirect(w, r, site.Address+r.URL.Path, http.StatusSeeOther)
		return
	case here && site.Open && strings.HasPrefix(site.Address, "https://"):
		h.Set("Strict-Transport-Security", "max-age=31536000")
	}
	// These take a key, not a cookie, so a page of another site gains nothing here.
	if isPublic(r.URL.Path) && r.URL.Path != "/healthz" && !nearby(from) && !site.Agents {
		refuse(w, 403, "agents and programs can come in only from this machine's own network; whoever runs this can let them in from the internet under People, Agents")
		return
	}
	if isPublic(r.URL.Path) {
		s.public(w, r, from)
		return
	}
	if !s.knownHost(r.Host) {
		s.wrongHost(w, r)
		return
	}
	ca := s.phone
	if site.Open && here {
		ca = nil // nobody needs it there, and it names the networks it is for
	}
	if UIAsset(w, r) || AppFiles(s.app, ca, w, r) {
		return
	}
	h.Set("Cache-Control", "no-store, no-transform") // a proxy must not rewrite a page either
	ow := &oopsWriter{ResponseWriter: w, s: s, r: r}
	w = ow
	defer ow.finish()
	// A key is for the API only. Here only a person's cookie counts.
	if r.Header.Get("Authorization") != "" {
		http.Error(w, "keys work only under /api/v1; these pages need a person signed in", 403)
		return
	}
	// Another site may not make this browser press buttons here. A service that says
	// who somebody is answers from its own page; ssoBack checks that answer.
	if r.Method != "GET" && !ssoAnswer.MatchString(r.URL.Path) {
		o, err := url.Parse(r.Header.Get("Origin"))
		if err != nil || o.Host != r.Host {
			http.Error(w, "request from another site", 403)
			return
		}
	}
	if s.atDoor(w, r, here) {
		return
	}
	// When its name leads to another machine, sending the person there is a dead end:
	// they would sign in to that one. Here they still get in from the own network.
	if site.Open && !here && s.e.leadsSeen() != leadsElsewhere {
		if r.Method != "GET" {
			http.Error(w, "sign in at "+site.Address, 401)
			return
		}
		http.Redirect(w, r, site.Address+r.URL.Path, http.StatusSeeOther)
		return
	}
	if s.startRoute(w, r) {
		return
	}
	if r.URL.Path == signedInAt && r.Method == "GET" {
		s.signedIn(w, r)
		return
	}
	if r.URL.Path == "/login" {
		s.login(w, r)
		return
	}
	if r.URL.Path == "/login/ask" {
		s.askIn(w, r)
		return
	}
	// A published site's page polls its data from an opaque origin, with
	// a per-site token instead of a cookie; see sites.go.
	if s.serveSiteDataByToken(w, r) {
		return
	}
	p, t, ok := s.who(r)
	ow.in, ow.p = ok && p.Name != "", p
	switch {
	case !ok && r.Method == "GET" && r.URL.Path == "/phone":
		h.Set("Content-Type", "text/html; charset=utf-8")
		renderPhoneGuide(w, PhonePage{Shell: Shell{App: s.app, Title: "On your phone"}, Guide: s.guide(r)})
	case !ok && r.Method == "GET" && r.URL.Path != "/seq":
		http.Redirect(w, r, "/login", http.StatusSeeOther)
	case !ok:
		http.Error(w, "sign in first", 401)
	// At the site's address everybody has a passkey. Whoever came in with a code or a
	// token makes one before anything else.
	case here && p.Name != "" && !t.strong() && r.URL.Path != "/seq" && r.URL.Path != "/logout":
		if r.Method != "GET" {
			http.Error(w, "make your passkey first", 403)
			return
		}
		http.Redirect(w, r, "/passkey", http.StatusSeeOther)
	case p.Name == "" && r.URL.Path != "/setup" && r.URL.Path != "/people" && r.URL.Path != "/seq":
		http.Redirect(w, r, "/setup", http.StatusSeeOther)
	default:
		ctx := context.WithValue(context.WithValue(r.Context(), viewerKey{}, p), ticketKey{}, t)
		s.mux.ServeHTTP(w, r.WithContext(ctx))
	}
}

var ssoAnswer = regexp.MustCompile(`^/sso/[a-z]+/back$`)

type viewerKey struct{}

type ticketKey struct{}

func session(r *http.Request) ticket {
	t, _ := r.Context().Value(ticketKey{}).(ticket)
	return t
}

func viewer(r *http.Request) model.Person {
	p, _ := r.Context().Value(viewerKey{}).(model.Person)
	return p
}

var tailscale = netip.MustParsePrefix("100.64.0.0/10")

// cameUnencrypted: the browser opened the site's own name without HTTPS, so it is sent
// to the https address. When a proxy in front says the browser used HTTPS, that is
// believed whoever the proxy is: sending it to the same address again would only bring
// it back here, round and round (a tunnel that reaches this machine from an address
// outside its own network, such as a public IPv6 one, did exactly that).
func cameUnencrypted(r *http.Request) bool {
	if r.TLS != nil {
		return false
	}
	proto, _, _ := strings.Cut(r.Header.Get("X-Forwarded-Proto"), ",")
	switch strings.ToLower(strings.TrimSpace(proto)) {
	case "https":
		return false
	case "http":
		return true
	}
	if v := r.Header.Get("Cf-Visitor"); strings.Contains(v, `"https"`) {
		return false
	}
	return !nearby(peer(r))
}

func nearby(a netip.Addr) bool {
	return a.IsLoopback() || a.IsPrivate() || a.IsLinkLocalUnicast() || tailscale.Contains(a)
}

func plural(n int, what string) string {
	if n != 1 {
		what += "s"
	}
	return strconv.Itoa(n) + " " + what
}
