package daemon

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"zmora/internal/core"
	"zmora/internal/model"
	"zmora/internal/sso"
	"zmora/internal/webauthn"
)

// The door is what somebody passes to get in at the site's address: a passkey, always.
// An invite, a service such as Apple, or a recovery code only leads up to making one.

const (
	doorLasts   = 15 * time.Minute
	doorsMost   = 5000
	doorsPerDev = 60 // from one address in doorLasts
	freshFor    = 15 * time.Minute
	byPasskey   = "passkey"
	strongID    = "pk-" // sessions begun with a passkey
)

// door is one visit, kept by the browser's cookie.
type door struct {
	until     time.Time
	why       string // in, join, back, add, link or connect
	invite    string
	skip      bool   // goes on without a service
	person    string // who it is about, once known
	proved    bool   // may make a passkey for person without one
	name      string // chosen by somebody new
	challenge []byte
	handle    []byte
	ask       sso.Ask
	kind      string
	who       *sso.Who
	codes     []string // new recovery codes, until they were seen
	connect   *connecting
}

type doors struct {
	mu     sync.Mutex
	by     map[string]door
	lately limiter
}

func (x *doors) put(key string, d door) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.by == nil {
		x.by = map[string]door{}
	}
	now, oldest := time.Now(), ""
	for k, o := range x.by {
		if now.After(o.until) {
			delete(x.by, k)
		} else if oldest == "" || o.until.Before(x.by[oldest].until) {
			oldest = k
		}
	}
	if _, there := x.by[key]; !there && len(x.by) >= doorsMost {
		delete(x.by, oldest)
	}
	x.by[key] = d
}

func (x *doors) get(key string) (door, bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	d, ok := x.by[key]
	return d, ok && time.Now().Before(d.until)
}

// question takes the challenge out, so that it is answered once.
func (x *doors) question(key string) (d door, ok bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	d, ok = x.by[key]
	ok = ok && time.Now().Before(d.until) && len(d.challenge) > 0
	if ok {
		o := d
		o.challenge = nil
		x.by[key] = o
	}
	return d, ok
}

// asked takes the request to a service out, for the same reason.
func (x *doors) asked(key, kind string) (d door, ok bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	d, ok = x.by[key]
	ok = ok && time.Now().Before(d.until) && d.ask.State != "" && d.kind == kind
	if ok {
		o := d
		o.ask, o.kind = sso.Ask{}, ""
		x.by[key] = o
	}
	return d, ok
}

func (x *doors) drop(key string) {
	x.mu.Lock()
	defer x.mu.Unlock()
	delete(x.by, key)
}

func random(n int) []byte {
	b := make([]byte, n)
	rand.Read(b)
	return b
}

// Where a request is and who sent it.

// visitor is the address a request really comes from. A proxy on this network says
// who it speaks for; the last name in its list is the only one it saw itself.
func visitor(r *http.Request) (netip.Addr, error) {
	ap, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return netip.Addr{}, err
	}
	peer := ap.Addr().Unmap()
	if !nearby(peer) {
		return peer, nil
	}
	list := r.Header.Values("X-Forwarded-For")
	if len(list) == 0 {
		if r.Header.Get("Forwarded") != "" || r.Header.Get("X-Real-Ip") != "" || r.Header.Get("Cf-Connecting-Ip") != "" {
			return peer, errors.New("the proxy in front has to send X-Forwarded-For")
		}
		return peer, nil
	}
	parts := strings.Split(list[len(list)-1], ",")
	last := strings.TrimSpace(parts[len(parts)-1])
	a, err := netip.ParseAddr(strings.Trim(last, "[]"))
	if err != nil {
		if ap, err2 := netip.ParseAddrPort(last); err2 == nil {
			a, err = ap.Addr(), nil
		}
	}
	return a.Unmap(), err
}

// peer is who holds the other end of the connection: a visitor, or the proxy.
func peer(r *http.Request) netip.Addr {
	ap, _ := netip.ParseAddrPort(r.RemoteAddr)
	return ap.Addr().Unmap()
}

// group is what is counted as one visitor: people get a whole /64 of IPv6.
func group(addr string) string {
	if a, err := netip.ParseAddr(addr); err == nil && a.Is6() {
		if p, err := a.Prefix(64); err == nil {
			return p.String()
		}
	}
	return addr
}

func (s *web) site() model.Site { return s.e.cfg.Settings.Config().Public() }

// atSite: the page was opened at the site's own address, where passkeys work.
func (s *web) atSite(r *http.Request) bool {
	u, err := url.Parse(s.site().Address)
	if err != nil || u.Host == "" {
		return false
	}
	h := strings.TrimSuffix(strings.ToLower(r.Host), map[string]string{"https": ":443", "http": ":80"}[u.Scheme])
	return h == u.Host
}

// plain: nothing encrypted this request. Behind a proxy that is the proxy's business,
// which sends people without it to the encrypted address.
func plain(r *http.Request) bool { return r.TLS == nil && r.Header.Get("X-Forwarded-For") == "" }

// secure says if a cookie may only travel encrypted.
func (s *web) secure(r *http.Request) bool {
	return s.tls || r.TLS != nil || s.atSite(r) && strings.HasPrefix(s.site().Address, "https://")
}

func (t ticket) strong() bool { return strings.HasPrefix(t.id, strongID) }

// fresh: somebody showed a passkey just now.
func (t ticket) fresh() bool {
	return t.strong() && time.Since(time.Unix(0, t.issued)) < freshFor
}

// errSure is answered with the page that asks for the passkey again.
var errSure = errors.New("show your passkey again first")

// sure is the step-up for changes that make a way in or open the machine up:
// adding an agent, updating, YOLO, host actions, invites, accounts. An owner
// who is already signed in is not asked again (Dec 30, the owner's call:
// "i dont think we need to authenticate if the user is already logged in").
// Signing in itself still takes the passkey, cards for spending, deleting
// and sending still ask, and everybody who is not an owner still shows a
// fresh passkey for these changes. What this gives up, plainly: a browser
// left signed in as an owner, or a stolen owner session, can do owner admin
// without the passkey until the session ends or is signed out everywhere.
func (s *web) sure(r *http.Request) error {
	if viewer(r).Owner {
		return nil
	}
	if (s.site().Open && !s.lanAnyway(r) || s.atSite(r)) && !session(r).fresh() {
		return errSure
	}
	return nil
}

// sureBack is the step-up address that returns to the page the person was
// on. The form's own page is the fallback; a referer from this site wins,
// so starting on Agents or Health ends back there, not on People or Your
// account. Fragments never travel in a referer, so the fallback's fragment
// is kept when the page is the same.
func sureBack(r *http.Request, fallback string) string {
	to := fallback
	if from := samePath(r.Referer()); from != "" && sureTo(from) == from {
		to = from
		if path, frag, ok := strings.Cut(fallback, "#"); ok && path == from {
			to = from + "#" + frag
		}
	}
	return "/sure?to=" + url.QueryEscape(to)
}

// sured is post for pages where a change needs a fresh passkey.
func (s *web) sured(path, back string, do func(r *http.Request) (string, error)) {
	s.post(path, func(r *http.Request) (string, error) {
		if err := s.sure(r); err != nil {
			return sureBack(r, back), nil
		}
		return do(r)
	})
}

// closedOnly refuses codes, tokens and numbers on an open site.
func (e *Engine) closedOnly() error {
	if e.cfg.Settings.Config().Public().Open {
		return errors.New("this site is open to the internet, so people sign in only with a passkey. Whoever lost theirs needs a link for a new one from an owner")
	}
	return nil
}

func (s *web) doorCookie(r *http.Request) string {
	if strings.HasPrefix(s.site().Address, "https://") {
		return "__Host-zmora-door"
	}
	return "zmora-door"
}

// begin starts a visit. Its cookie has to come back when Apple posts its answer from
// its own page, so it is not limited to this site; all it does is go on with a visit.
func (s *web) begin(w http.ResponseWriter, r *http.Request, d door) (string, error) {
	if !s.doors.lately.take(group(remote(r)), doorsPerDev, doorLasts) {
		return "", errors.New("that was tried many times from here; wait a quarter of an hour")
	}
	key := rand.Text()
	d.until = time.Now().Add(doorLasts)
	s.doors.put(tokenHash(key), d)
	c := &http.Cookie{Name: s.doorCookie(r), Value: key, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: int(doorLasts.Seconds())}
	if s.secure(r) {
		c.Secure, c.SameSite = true, http.SameSiteNoneMode
	}
	http.SetCookie(w, c)
	return tokenHash(key), nil
}

func (s *web) visit(r *http.Request) (string, door, bool) {
	c, err := r.Cookie(s.doorCookie(r))
	if err != nil {
		return "", door{}, false
	}
	key := tokenHash(c.Value)
	d, ok := s.doors.get(key)
	return key, d, ok
}

// noteAccount writes down who can get in, and since when. alert also tells the person.
func (s *web) noteAccount(r *http.Request, by, person, what string, alert bool) error {
	return s.e.noteAccount(core.AccountChanged{What: what, By: by, Person: person, Device: deviceName(r.UserAgent()), From: remote(r), Alert: alert})
}

func (e *Engine) noteAccount(x core.AccountChanged) error {
	return e.commit(core.EvAccount, cmp.Or(x.Person, x.By), "", x)
}

// The pages.

// DoorService is a button that asks a service who somebody is.
type DoorService struct{ Kind, Name, Href string }

// DoorPage is every page on the way in. Step says which.
type DoorPage struct {
	Shell
	Step     string
	Services []DoorService
	By       string // who invited
	Person   string // an account that is there
	Name     string // suggested for a new one
	Known    string // the service that said who it is
	Only     string // the service or address an invite is for
	Owner    bool
	May      bool // may go on without a service
	Weak     bool // other ways to sign in work too
	Codes    []string
	Until    string
	To       string
	Allow    *AllowAsk
	First    bool // makes the first passkey for an account that is there
}

func (s *web) doorShell(title, problem string) Shell {
	return Shell{App: s.app, Title: title, Error: problem}
}

func (s *web) services(why, only string) (out []DoorService) {
	for _, c := range s.e.cfg.Settings.SSO() {
		if only == "" || only == c.Kind {
			out = append(out, DoorService{c.Kind, sso.Name(c.Kind), "/sso/" + c.Kind + "?for=" + why})
		}
	}
	return out
}

func (s *web) lost(w http.ResponseWriter, code int, title, text string) {
	put(w, code, DoorPage{Shell: s.doorShell(title, uiUpper(text)), Step: "lost"})
}

// atDoor answers the pages for people who are not in yet. here says if the page was
// opened at the site's address; nowhere else can a passkey work.
func (s *web) atDoor(w http.ResponseWriter, r *http.Request, here bool) bool {
	p := r.URL.Path
	first, _, _ := strings.Cut(strings.TrimPrefix(p, "/"), "/")
	if !slices.Contains([]string{"join", "sso", "pass", "recover", "sure", "codes", "passkey", "allow"}, first) && !(here && p == "/login" && r.Method == "GET") {
		return false
	}
	if !here {
		if a := s.site().Address; a != "" && r.Method == "GET" {
			http.Redirect(w, r, a+p, http.StatusSeeOther)
		} else {
			s.lost(w, 404, "Passkeys do not work here", "Passkeys and invites need an address with a name, such as zmora.example.com. The person who runs this sets it under Settings, Sign-in and invites.")
		}
		return true
	}
	if a := s.site().Address; r.Method == "GET" && plain(r) && strings.HasPrefix(a, "https://") {
		http.Redirect(w, r, a+p, http.StatusSeeOther)
		return true
	}
	s.doorMux.ServeHTTP(w, r)
	return true
}

func (s *web) doorRoutes() {
	s.doorMux = http.NewServeMux()
	page := func(path string, do http.HandlerFunc) { s.doorMux.HandleFunc(path, do) }
	page("GET /login", func(w http.ResponseWriter, r *http.Request) {
		if _, t, ok := s.who(r); ok && t.strong() {
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		p := DoorPage{Shell: s.doorShell("Sign in", ""), Step: "in", Services: s.services("back", ""), Weak: !s.site().Open}
		if s.unclaimed() { // a button for a passkey nobody has would be a dead end
			p.Title, p.Step, p.Services = "Set it up", "first", nil
		}
		put(w, 200, p)
	})
	page("GET /join", func(w http.ResponseWriter, r *http.Request) {
		put(w, 200, DoorPage{Shell: s.doorShell("You are invited", ""), Step: "join"})
	})
	page("POST /join", s.join)
	page("GET /join/you", s.joinYou)
	page("GET /sso/{kind}", s.ssoAsk)
	page("GET /sso/{kind}/back", s.ssoBack)
	page("POST /sso/{kind}/back", s.ssoBack)
	page("POST /pass/ask", s.passAsk)
	page("POST /pass/in", s.passIn)
	page("POST /pass/new", s.passNew)
	page("POST /pass/keep", s.passKeep)
	page("GET /recover", s.recover)
	page("POST /recover", s.recoverCode)
	page("GET /recover/you", s.recoverYou)
	page("POST /recover/reset", s.recoverReset)
	page("POST /recover/go", s.recoverGo)
	// For somebody signed in.
	page("GET /passkey", func(w http.ResponseWriter, r *http.Request) {
		p, t, ok := s.who(r)
		if !ok || p.Name == "" || t.strong() {
			http.Redirect(w, r, "/me", http.StatusSeeOther)
			return
		}
		a, err := s.e.access.read()
		if err != nil {
			s.lost(w, 500, "Not now", err.Error())
			return
		}
		put(w, 200, DoorPage{Shell: s.doorShell("Make your passkey", ""), Step: "passkey", Person: p.Name, May: len(a.of(p.Name).at(s.site().Host())) > 0})
	})
	page("GET /sure", func(w http.ResponseWriter, r *http.Request) {
		put(w, 200, DoorPage{Shell: s.doorShell("Is it you?", ""), Step: "sure", To: sureTo(r.URL.Query().Get("to"))})
	})
	page("GET /allow", s.allow)
	page("POST /allow", s.allow)
	page("GET /codes", func(w http.ResponseWriter, r *http.Request) {
		p, _, ok := s.who(r)
		_, d, there := s.visit(r)
		if !ok || !there || len(d.codes) == 0 || d.person != p.Name {
			http.Redirect(w, r, "/me", http.StatusSeeOther)
			return
		}
		put(w, 200, DoorPage{Shell: s.doorShell("Your recovery codes", ""), Step: "codes", Person: p.Name, Codes: d.codes})
	})
	page("POST /codes", func(w http.ResponseWriter, r *http.Request) {
		if key, _, ok := s.visit(r); ok {
			s.doors.drop(key)
		}
		http.Redirect(w, r, "/", http.StatusSeeOther)
	})
}

// chatPage is a chat, which a card sends its person back to after the passkey.
var chatPage = regexp.MustCompile(`^/c/[A-Za-z0-9_-]{1,64}$`)

// sureTo is where the passkey page sends somebody back to: the page they
// were on, so a step-up never dumps them somewhere else to navigate back
// from (Dec 30: adding an agent landed on People, updating landed on Your
// account, because only a few pages were let through). Any plain path on
// this site goes, with a plain fragment; anything that could leave the
// site, carry a query, or climb out of a folder does not.
var surePage = regexp.MustCompile(`^/[A-Za-z0-9][A-Za-z0-9/_-]{0,120}(#[A-Za-z0-9_-]{1,40})?$`)

func sureTo(to string) string {
	if to == "/" || surePage.MatchString(to) && !strings.Contains(to, "..") {
		return to
	}
	return "/me"
}

// Invites.

func (s *web) join(w http.ResponseWriter, r *http.Request) {
	if !form(w, r) {
		return
	}
	secret := joinSecret(r.PostForm.Get("invite"))
	a, err := s.e.access.read()
	if err == nil && s.tries.limited(group(remote(r))) {
		err = errors.New("there were too many wrong tries from here; wait a minute")
	}
	var i *Invite
	if err == nil {
		if i, err = a.invite(secret, time.Now()); err != nil {
			s.tries.failed(group(remote(r)))
		}
	}
	if err == nil {
		_, err = s.begin(w, r, door{why: "join", invite: secret, person: i.For, proved: i.For != "", handle: random(16)})
	}
	if err != nil {
		s.lost(w, 403, "This invite does not work", err.Error())
		return
	}
	http.Redirect(w, r, "/join/you", http.StatusSeeOther)
}

func (s *web) joinYou(w http.ResponseWriter, r *http.Request) {
	key, d, ok := s.visit(r)
	if !ok || d.why != "join" {
		s.lost(w, 403, "Open your invite again", "That took too long, or this is another browser. Your invite is not used up: open the link in the message once more.")
		return
	}
	a, err := s.e.access.read()
	var i *Invite
	if err == nil {
		i, err = a.invite(d.invite, time.Now())
	}
	if err != nil {
		s.lost(w, 403, "This invite does not work", err.Error())
		return
	}
	p := DoorPage{Shell: s.doorShell("You are invited", ""), Step: "join-new", By: i.By, Owner: i.Owner}
	if i.By == machine {
		p.By = ""
	}
	if i.For != "" {
		p.Step, p.Person, p.First = "back-new", i.For, len(a.of(i.For).at(s.here().RP)) == 0
		put(w, 200, p)
		return
	}
	bound := i.Kind != "" || i.Email != ""
	if r.URL.Query().Get("skip") != "" && !bound {
		d.skip = true
		s.doors.put(key, d)
	}
	if d.who != nil {
		if err := i.fits(d.who); err != nil {
			p.Error, d.who = uiUpper(err.Error())+".", nil
		} else {
			p.Name, p.Known = d.who.Name, sso.Name(d.who.Kind)
		}
	}
	if p.Services = s.services("join", i.Kind); d.who == nil && !d.skip && (bound || len(p.Services) > 0) {
		p.Step, p.May, p.Only = "join-who", !bound, i.Email
	}
	put(w, 200, p)
}

// Services.

func (s *web) client(kind string) (sso.Client, bool) {
	all := s.e.cfg.Settings.SSO()
	i := slices.IndexFunc(all, func(c sso.Client) bool { return c.Kind == kind })
	if i < 0 {
		return sso.Client{}, false
	}
	return all[i], true
}

func (s *web) ssoAsk(w http.ResponseWriter, r *http.Request) {
	c, ok := s.client(r.PathValue("kind"))
	if !ok {
		s.lost(w, 404, "Not set up", "This site does not use that service.")
		return
	}
	key, d, there := s.visit(r)
	var err error
	switch why := r.URL.Query().Get("for"); why {
	case "join":
		if !there || d.why != "join" {
			http.Redirect(w, r, "/join/you", http.StatusSeeOther)
			return
		}
	case "link":
		p, t, in := s.who(r)
		if !in || !t.fresh() && !p.Owner {
			http.Redirect(w, r, sureBack(r, "/me"), http.StatusSeeOther)
			return
		}
		d = door{why: "link", person: p.Name}
		key, err = s.begin(w, r, d)
	default:
		d = door{why: "back"}
		key, err = s.begin(w, r, d)
	}
	if err != nil {
		s.lost(w, 429, "Not now", err.Error())
		return
	}
	d, _ = s.doors.get(key)
	d.ask, d.kind = sso.NewAsk(), c.Kind
	s.doors.put(key, d)
	http.Redirect(w, r, c.URL(d.ask), http.StatusSeeOther)
}

// ssoBack is where a service sends people back to. Apple does it with a form from
// its own page, which is why this one route takes a request from another site: the
// state in it has to be the one this browser went out with.
func (s *web) ssoBack(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	kind := r.PathValue("kind")
	c, ok := s.client(kind)
	key, _, there := s.visit(r)
	d, was := s.doors.asked(key, kind)
	if !ok || !there || !was || r.ParseForm() != nil {
		s.lost(w, 403, "Start again", "That took too long, or this is another browser.")
		return
	}
	got := r.URL.Query()
	if r.Method == "POST" {
		got = r.PostForm
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	who, err := c.Answer(ctx, d.ask, got)
	if err != nil {
		if errors.Is(err, sso.ErrCancelled) {
			http.Redirect(w, r, map[string]string{"join": "/join/you"}[d.why]+map[bool]string{true: "", false: "/login"}[d.why == "join"], http.StatusSeeOther)
			return
		}
		s.lost(w, 502, "That did not work", uiUpper(err.Error())+".")
		return
	}
	a, err := s.e.access.read()
	if err != nil {
		s.lost(w, 500, "Not now", err.Error())
		return
	}
	mine := a.linked(who.Kind, who.ID)
	d.ask, d.kind = sso.Ask{}, ""
	switch d.why {
	case "join":
		if mine != nil {
			s.lost(w, 409, "You are here already", "That "+sso.Name(kind)+" account belongs to somebody here. Sign in instead of using the invite.")
			return
		}
		d.who = &who
		s.doors.put(key, d)
		http.Redirect(w, r, "/join/you", http.StatusSeeOther)
	case "link":
		err := s.e.access.update(func(a *accounts) error { return a.link(d.person, who, time.Now()) })
		if err == nil {
			err = s.noteAccount(r, d.person, d.person, "linked "+sso.Name(kind)+" to the account of "+d.person, true)
		}
		s.doors.drop(key)
		if err != nil {
			s.lost(w, 409, "Not linked", uiUpper(err.Error())+".")
			return
		}
		// Coming from another site, this request did not bring the session. A page of
		// this site goes on from here.
		put(w, 200, DoorPage{Shell: s.doorShell("Linked", ""), Step: "on", To: "/me"})
	default:
		if mine == nil {
			s.lost(w, 403, "Nobody here by that account", "No account here belongs to that "+sso.Name(kind)+" account. New people need an invite from somebody who runs this.")
			return
		}
		d.person = mine.Person
		s.doors.put(key, d)
		http.Redirect(w, r, "/recover/you", http.StatusSeeOther)
	}
}

// Passkeys.

func problem(w http.ResponseWriter, code int, err error) {
	reply(w, code, map[string]string{"error": uiUpper(err.Error())})
}

func (s *web) here() webauthn.Site {
	x := s.site()
	return webauthn.Site{RP: x.Host(), Origin: x.Address}
}

func (s *web) passAsk(w http.ResponseWriter, r *http.Request) {
	q := random(32)
	if _, err := s.begin(w, r, door{why: "in", challenge: q}); err != nil {
		problem(w, 429, err)
		return
	}
	reply(w, 200, map[string]any{"challenge": webauthn.B64.EncodeToString(q), "rpId": s.here().RP, "timeout": 300000, "userVerification": "required"})
}

func answered(r *http.Request, name string) []byte {
	b, _ := webauthn.B64.DecodeString(strings.TrimRight(r.PostForm.Get(name), "="))
	return b
}

func (s *web) passIn(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
	from := group(remote(r))
	key, _, _ := s.visit(r)
	d, ok := s.doors.question(key)
	switch {
	case r.ParseForm() != nil:
		problem(w, 400, errors.New("the browser's answer cannot be read"))
		return
	case s.tries.limited(from):
		w.Header().Set("Retry-After", "60")
		problem(w, 429, errors.New("there were too many wrong tries from here; wait a minute"))
		return
	case !ok || d.why != "in":
		problem(w, 409, errors.New("that took too long; try again"))
		return
	}
	var p model.Person
	stopped := false
	err := s.e.access.update(func(a *accounts) error {
		x, k := a.passkey(answered(r, "id"))
		if k == nil || k.RP != s.here().RP {
			return errors.New("that passkey is not known here; it may have been removed")
		}
		var there bool
		if p, there = s.e.cfg.Settings.Config().Person(x.Person); !there {
			return errors.New("that account was removed")
		}
		now, err := webauthn.Check(k.Key, webauthn.Answer{ClientData: answered(r, "client"), AuthData: answered(r, "auth"), Signature: answered(r, "sig")}, d.challenge, s.here())
		if err != nil {
			return err
		}
		k.Key, k.Used = now, stamp(time.Now())
		stopped = x.Reset.state(time.Now()) != "gone"
		x.Reset = nil // they have a passkey, so nobody needs to replace it
		return nil
	})
	if err != nil {
		s.tries.failed(from)
		problem(w, 403, err)
		return
	}
	s.doors.drop(key)
	if stopped {
		err = s.noteAccount(r, p.Name, p.Name, "signed in with a passkey, so the request to replace the passkeys of "+p.Name+" ended", true)
	}
	if old, t, in := s.who(r); err == nil && in && old.Name == p.Name {
		err = s.ended.end(t, false)
	}
	if err == nil {
		err = s.enter(w, r, p, byPasskey)
	}
	if err != nil {
		problem(w, 500, err)
		return
	}
	reply(w, 200, map[string]string{"to": "/"})
}

// newName checks what somebody new wants to be called.
func (s *web) newName(name string) (string, error) {
	n := slug(name)
	if n == "" || n == "system" {
		return "", errors.New("a name needs letters a to z or digits")
	}
	if _, ok := s.e.cfg.Settings.Config().Person(n); ok {
		return "", errors.New("somebody here is called that already; choose another name")
	}
	return n, nil
}

// passNew asks for a new passkey: of somebody invited, of somebody who proved
// themselves another way, or of somebody signed in who shows one more.
func (s *web) passNew(w http.ResponseWriter, r *http.Request) {
	if !form(w, r) {
		return
	}
	key, d, ok := s.visit(r)
	who := d.person
	switch {
	case ok && d.why == "join" && d.person == "":
		n, err := s.newName(r.PostForm.Get("name"))
		if err != nil {
			problem(w, 409, err)
			return
		}
		d.name, who = n, n
	case ok && (d.why == "join" || d.why == "back") && d.proved:
	default:
		p, t, in := s.who(r)
		if !in || p.Name == "" {
			problem(w, 401, errors.New("sign in first"))
			return
		}
		if t.strong() && !t.fresh() && !p.Owner {
			problem(w, 403, errSure)
			return
		}
		d, who = door{why: "add", person: p.Name}, p.Name
		var err error
		if key, err = s.begin(w, r, d); err != nil {
			problem(w, 429, err)
			return
		}
		d, _ = s.doors.get(key)
	}
	a, err := s.e.access.read()
	if err != nil {
		problem(w, 500, err)
		return
	}
	d.challenge = random(32)
	not := []string{}
	if d.name == "" {
		x := a.of(who)
		if d.handle = x.Handle; len(d.handle) == 0 {
			d.handle = random(16)
		}
		for _, k := range x.at(s.here().RP) {
			not = append(not, webauthn.B64.EncodeToString(k.ID))
		}
	}
	s.doors.put(key, d)
	reply(w, 200, map[string]any{"challenge": webauthn.B64.EncodeToString(d.challenge), "rp": map[string]string{"id": s.here().RP, "name": s.app},
		"user": map[string]string{"id": webauthn.B64.EncodeToString(d.handle), "name": who, "displayName": who}, "algs": webauthn.Algorithms, "not": not, "timeout": 300000})
}

func (s *web) passKeep(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
	key, _, _ := s.visit(r)
	d, ok := s.doors.question(key)
	if r.ParseForm() != nil || !ok || d.why == "in" || d.why == "link" {
		problem(w, 409, errors.New("that took too long; try again"))
		return
	}
	k, err := webauthn.Register(answered(r, "client"), answered(r, "att"), d.challenge, s.here())
	if err != nil {
		problem(w, 403, err)
		return
	}
	now, rp, label := time.Now(), s.here().RP, deviceName(r.UserAgent())
	var old ticket
	what := ""
	switch {
	case d.why == "join" && d.name != "":
		what = d.name + " joined with an invite and a passkey"
		d.codes, err = s.newcomer(d, rp, label, k, now)
		d.person = d.name
	case d.why == "add":
		p, t, in := s.who(r)
		if !in || p.Name != d.person || t.strong() && !t.fresh() && !p.Owner {
			problem(w, 401, errors.New("sign in first"))
			return
		}
		old, what = t, "added a passkey for "+d.person
	case d.proved && (d.why == "join" || d.why == "back"):
		what = "made a new passkey for " + d.person + " without an old one"
	default:
		problem(w, 403, errors.New("that is not allowed"))
		return
	}
	if d.name == "" {
		err = s.e.access.update(func(a *accounts) error {
			if _, there := s.e.cfg.Settings.Config().Person(d.person); !there {
				return errors.New("that account was removed")
			}
			if d.why == "join" {
				if _, err := a.use(d.invite, d.person, nil, now); err != nil {
					return err
				}
			}
			a.of(d.person).Handle = d.handle
			if err := a.addPasskey(d.person, rp, label, k, now); err != nil {
				return err
			}
			if len(a.of(d.person).Codes) == 0 {
				d.codes = a.newCodes(d.person)
			}
			return nil
		})
	}
	if err != nil {
		problem(w, 409, err)
		return
	}
	p, _ := s.e.cfg.Settings.Config().Person(d.person)
	err = s.noteAccount(r, d.person, d.person, what, d.name == "")
	switch {
	case err != nil:
	case d.proved: // the old devices may be in other hands
		err = s.ended.end(ticket{name: p.Name}, true)
	case old.id != "":
		err = s.ended.end(old, false)
	}
	if err == nil {
		err = s.enter(w, r, p, byPasskey)
	}
	if err != nil {
		problem(w, 500, err)
		return
	}
	d.challenge, d.proved, d.invite, d.name, d.why = nil, false, "", "", "seen"
	s.doors.put(key, d)
	to := "/me"
	if len(d.codes) > 0 {
		to = "/codes"
	}
	reply(w, 200, map[string]string{"to": to})
}

// newcomer spends the invite and makes the person, both or neither.
func (s *web) newcomer(d door, rp, label string, k webauthn.Key, now time.Time) (codes []string, err error) {
	set, made := s.e.cfg.Settings, false
	err = s.e.access.update(func(a *accounts) error {
		if _, err := s.newName(d.name); err != nil {
			return err
		}
		i, err := a.use(d.invite, d.name, d.who, now)
		if err != nil {
			return err
		}
		if i.For != "" {
			return errInvite
		}
		// Whatever an earlier person of that name left.
		a.Accounts = slices.DeleteFunc(a.Accounts, func(x Account) bool { return x.Person == d.name })
		a.of(d.name).Handle = d.handle
		if err := a.addPasskey(d.name, rp, label, k, now); err != nil {
			return err
		}
		if d.who != nil {
			if err := a.link(d.name, *d.who, now); err != nil {
				return err
			}
		}
		codes = a.newCodes(d.name)
		err = set.Update(func(c *model.Config) error {
			if _, ok := c.Person(d.name); ok {
				return errors.New("somebody here is called that already; choose another name")
			}
			c.People = append(c.People, model.Person{Name: d.name, Owner: i.Owner || len(c.People) == 0})
			return nil
		}, nil)
		made = err == nil
		return err
	})
	if err != nil && made { // the accounts could not be written
		set.Update(func(c *model.Config) error {
			c.People = slices.DeleteFunc(c.People, func(p model.Person) bool { return p.Name == d.name })
			return nil
		}, nil)
	}
	return codes, err
}

// Getting back in without a passkey.

const resetCookie = "zmora-reset"

func (s *web) resetOf(r *http.Request) (person string, x *Reset) {
	c, err := r.Cookie(resetCookie)
	a, err2 := s.e.access.read()
	if err != nil || err2 != nil {
		return "", nil
	}
	for i := range a.Accounts {
		if x := a.Accounts[i].Reset; x != nil && same(x.Hash, tokenHash(c.Value)) && x.state(time.Now()) != "gone" {
			return a.Accounts[i].Person, x
		}
	}
	return "", nil
}

func (s *web) recover(w http.ResponseWriter, r *http.Request) {
	p := DoorPage{Shell: s.doorShell("No passkey here", ""), Step: "back", Services: s.services("back", "")}
	if who, x := s.resetOf(r); x != nil {
		p.Person, p.Until, p.Step = who, stamp(at(x.At).Add(resetWait)), "reset-"+x.state(time.Now())
	}
	put(w, 200, p)
}

func (s *web) recoverCode(w http.ResponseWriter, r *http.Request) {
	if !form(w, r) {
		return
	}
	from := group(remote(r))
	if s.tries.limited(from) {
		w.Header().Set("Retry-After", "60")
		s.lost(w, 429, "Wait a minute", "There were too many wrong tries from here.")
		return
	}
	who, left := "", 0
	err := s.e.access.update(func(a *accounts) (err error) {
		if who, err = a.useCode(r.PostForm.Get("code")); err == nil {
			left = len(a.of(who).Codes)
		}
		return err
	})
	if err == nil {
		err = s.noteAccount(r, who, who, "used a recovery code of "+who+"; "+uiCount(left, "code")+" left", true)
	}
	if err == nil {
		_, err = s.begin(w, r, door{why: "back", person: who, proved: true})
	}
	if err != nil {
		if errors.Is(err, errRecovery) {
			s.tries.failed(from)
		}
		put(w, 403, DoorPage{Shell: s.doorShell("No passkey here", uiUpper(err.Error())+"."), Step: "back", Services: s.services("back", "")})
		return
	}
	http.Redirect(w, r, "/recover/you", http.StatusSeeOther)
}

func (s *web) recoverYou(w http.ResponseWriter, r *http.Request) {
	_, d, ok := s.visit(r)
	if !ok || d.why != "back" || d.person == "" {
		http.Redirect(w, r, "/recover", http.StatusSeeOther)
		return
	}
	p := DoorPage{Shell: s.doorShell("Welcome back", ""), Step: "back-you", Person: d.person}
	if d.proved {
		p.Step = "back-new"
	}
	put(w, 200, p)
}

// recoverReset asks for new passkeys with nothing but a linked service. That is
// weaker than a passkey, so it takes a day, and the person is told at once.
func (s *web) recoverReset(w http.ResponseWriter, r *http.Request) {
	key, d, ok := s.visit(r)
	if !ok || d.why != "back" || d.person == "" || d.proved {
		http.Redirect(w, r, "/recover", http.StatusSeeOther)
		return
	}
	secret, now := rand.Text(), time.Now()
	err := s.e.access.update(func(a *accounts) error {
		if _, there := s.e.cfg.Settings.Config().Person(d.person); !there {
			return errors.New("that account was removed")
		}
		a.of(d.person).Reset = &Reset{Hash: tokenHash(secret), At: stamp(now)}
		return nil
	})
	if err == nil {
		err = s.noteAccount(r, d.person, d.person, "asked to replace the passkeys of "+d.person+"; it works from tomorrow unless you stop it", true)
	}
	if err != nil {
		s.lost(w, 500, "Not done", uiUpper(err.Error())+".")
		return
	}
	s.doors.drop(key)
	http.SetCookie(w, &http.Cookie{Name: resetCookie, Value: secret, Path: "/recover", HttpOnly: true, Secure: s.secure(r), SameSite: http.SameSiteLaxMode, MaxAge: int((resetWait + resetLasts).Seconds())})
	http.Redirect(w, r, "/recover", http.StatusSeeOther)
}

func (s *web) recoverGo(w http.ResponseWriter, r *http.Request) {
	who, x := s.resetOf(r)
	if x == nil || x.state(time.Now()) != "ready" {
		http.Redirect(w, r, "/recover", http.StatusSeeOther)
		return
	}
	if _, err := s.begin(w, r, door{why: "back", person: who, proved: true}); err != nil {
		s.lost(w, 429, "Not now", err.Error())
		return
	}
	http.Redirect(w, r, "/recover/you", http.StatusSeeOther)
}
