package daemon

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// An app on the web that takes connectors is given one address, /api/mcp. It asks who
// may let it in (OAuth 2.1 with PKCE), a person says yes with their passkey, and it
// gets short-lived tokens for one agent's account: the same limits, the same way to
// take it back. Nothing is given to anybody without that yes.

const (
	oauthPath    = "/api/v1/oauth/"
	mcpPath      = "/api/mcp"
	protectedDoc = "/.well-known/oauth-protected-resource"
	serverDoc    = "/.well-known/oauth-authorization-server"

	accessLasts  = time.Hour
	refreshLasts = 60 * 24 * time.Hour // without use
	refreshGrace = 2 * time.Minute     // an answer can get lost, or two ask at once
	grantLasts   = 2 * time.Minute
	signInsMost  = 5  // of one account
	tokensMost   = 60 // of one sign-in; the oldest go
)

// SignIn is one app that was let in to an agent's account.
type SignIn struct {
	ID     string  `json:"id"`
	App    string  `json:"app"`    // what it calls itself
	Back   string  `json:"back"`   // where the person was sent back to
	Client string  `json:"client"` // hash of its client id
	Made   string  `json:"made"`
	Tokens []Token `json:"tokens"`
}

// Token is what is kept of one: never the token itself.
type Token struct {
	Hash    string `json:"hash"`
	Ends    string `json:"ends"`
	Refresh bool   `json:"refresh,omitempty"`
	Spent   bool   `json:"spent,omitempty"` // exchanged for a newer one
}

var (
	errGrant  = errors.New("this sign-in does not work any more; connect again")
	errSignIn = errors.New("there is no such sign-in")
)

// client is an app that wants in. Its id says all there is to know about it, so that
// strangers who register leave nothing behind here. It proves nothing: a person
// decides, and sees where they will be sent.
type client struct {
	Name string   `json:"n"`
	Back []string `json:"b"`
}

func (c client) id() string {
	b, _ := json.Marshal(c)
	return "zc_" + base64.RawURLEncoding.EncodeToString(b)
}

func readClient(id string) (c client, err error) {
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(id, "zc_"))
	if err != nil || !strings.HasPrefix(id, "zc_") || len(id) > 4000 || json.Unmarshal(b, &c) != nil {
		return c, errors.New("this app is not known here; it has to register first")
	}
	return c, c.check()
}

func (c *client) check() error {
	c.Name = strings.Join(strings.Fields(Visible(c.Name)), " ")
	if c.Name == "" {
		c.Name = "An app"
	}
	if utf8.RuneCountInString(c.Name) > 60 {
		c.Name = string([]rune(c.Name)[:60])
	}
	if len(c.Back) == 0 || len(c.Back) > 5 {
		return errors.New("say one to five addresses to send people back to")
	}
	for _, b := range c.Back {
		if _, err := backTo(b); err != nil {
			return err
		}
	}
	return nil
}

func loopback(host string) bool {
	a, err := netip.ParseAddr(host)
	return host == "localhost" || err == nil && a.IsLoopback()
}

// backTo reads an address people are sent back to: https, or the person's own machine.
func backTo(s string) (*url.URL, error) {
	u, err := url.Parse(s)
	if err != nil || len(s) > 500 || u.Host == "" || u.User != nil || u.Fragment != "" || strings.Contains(s, "#") || Visible(s) != s ||
		u.Scheme != "https" && !(u.Scheme == "http" && loopback(u.Hostname())) {
		return nil, errors.New("people can be sent back only to an https address, or to a program on their own machine")
	}
	return u, nil
}

// goesTo: the address is one the app registered. A program on the person's machine
// listens on another port each time.
func (c client) goesTo(to string) bool {
	u, err := backTo(to)
	return err == nil && slices.ContainsFunc(c.Back, func(b string) bool {
		if b == to {
			return true
		}
		x, err := backTo(b)
		if err != nil || !loopback(u.Hostname()) || x.Scheme != u.Scheme || x.Hostname() != u.Hostname() {
			return false
		}
		return x.EscapedPath() == u.EscapedPath() && x.RawQuery == u.RawQuery
	})
}

// allowAsk is what an app asks for in the person's browser.
type allowAsk struct {
	client
	id, back, state, challenge string
}

var challengeRE = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

func (s *web) readAsk(q url.Values) (a allowAsk, err error) {
	for k, v := range q {
		if len(v) > 1 && k != "resource" {
			return a, errors.New("the app asked for something twice")
		}
	}
	a = allowAsk{id: q.Get("client_id"), back: q.Get("redirect_uri"), state: q.Get("state"), challenge: q.Get("code_challenge")}
	if a.client, err = readClient(a.id); err != nil {
		return a, err
	}
	switch {
	case !a.goesTo(a.back):
		return a, errors.New("the app wants you sent to an address it did not name before")
	case q.Get("response_type") != "code" || q.Get("code_challenge_method") != "S256" || !challengeRE.MatchString(a.challenge):
		return a, errors.New("the app did not ask in a safe way (it needs a code and PKCE with S256)")
	case len(a.state) > 2000:
		return a, errors.New("the app sent too much")
	}
	return a, s.thisResource(q["resource"])
}

// thisResource: a token is for one place. An app that means another gets none.
func (s *web) thisResource(all []string) error {
	for _, x := range all {
		if x = strings.TrimSuffix(x, "/"); x != s.site().Address && x != s.site().Address+mcpPath {
			return errors.New("the app asked for access to another place")
		}
	}
	return nil
}

// sends is the way back to the app.
func (a allowAsk) sends(issuer string, kv ...string) string {
	u, _ := url.Parse(a.back)
	q := u.Query()
	for i := 0; i < len(kv); i += 2 {
		q.Set(kv[i], kv[i+1])
	}
	if a.state != "" {
		q.Set("state", a.state)
	}
	q.Set("iss", issuer)
	u.RawQuery = q.Encode()
	return u.String()
}

func (a allowAsk) where() string {
	u, err := url.Parse(a.back)
	if err != nil || loopback(u.Hostname()) {
		return "this computer"
	}
	return u.Host
}

// AllowAsk is the page on which a person lets an app in, or does not.
type AllowAsk struct {
	App, Where, To string
	Here           bool // it runs on the person's own machine
	Accounts       []AgentItem
	New            AgentItem
}

// signsIn: apps can sign in where a passkey works and agents may come in.
func (s *web) signsIn(r *http.Request) bool {
	x := s.site()
	return x.Agents && s.atSite(r) && strings.HasPrefix(x.Address, "https://")
}

// allow is the page in the person's browser. It keeps nothing until they say yes.
func (s *web) allow(w http.ResponseWriter, r *http.Request) {
	// The app may have opened a window for this and wait for it to come back.
	w.Header().Set("Cross-Origin-Opener-Policy", "unsafe-none")
	if !s.signsIn(r) {
		s.lost(w, 404, "Not here", "Apps cannot sign in to agents' accounts at this address yet: agents may come in only from the own network. Whoever runs this can let them in from the internet under People, Agents, with one press.")
		return
	}
	a, err := s.readAsk(r.URL.Query())
	if err != nil {
		s.lost(w, 400, "This app cannot come in", err.Error()+". Nothing was given to it.")
		return
	}
	if r.Method == "POST" && !form(w, r) {
		return
	}
	to := "/allow?" + r.URL.RawQuery
	page := DoorPage{Shell: s.doorShell("Let an app in", ""), Step: "allow", To: to, Allow: &AllowAsk{App: a.Name, Where: a.where(), To: to, Here: a.where() == "this computer"}}
	p, t, ok := s.who(r)
	if ok && p.Name != "" && (t.fresh() || p.Owner && t.strong()) {
		page.Person = p.Name
		for _, k := range s.keys.list(func(k APIKey) bool { return k.Agent != nil && k.Person == p.Name && !k.Agent.over(time.Now()) }) {
			page.Allow.Accounts = append(page.Allow.Accounts, s.agentItem(p.Name, k))
		}
		page.Allow.New = AgentItem{Name: a.Name, Owner: p.Owner, Rights: Rights{Files: true, TaskUSD: 1, DayUSD: 5}}
	}
	if r.Method == "GET" {
		put(w, 200, page)
		return
	}
	do := r.PostForm.Get("do")
	if do == "no" {
		page.Step, page.To = "on", a.sends(s.site().Address, "error", "access_denied")
		put(w, 200, page)
		return
	}
	if page.Person == "" { // it took too long
		put(w, 200, page)
		return
	}
	code, k, err := s.letIn(r, page.Person, do, a)
	if err != nil {
		page.Error = uiUpper(err.Error())
		if g, bad := postedRights(r.PostForm); do == "new" && bad == nil {
			page.Allow.New = AgentItem{Name: r.PostForm.Get("name"), Owner: page.Allow.New.Owner, Rights: g}
		}
		put(w, 409, page)
		return
	}
	if err := s.e.noteChange(page.Person, "let %s at %s in to the account of the agent %s, from %s: %s", a.Name, a.where(), k.Name, group(remote(r)), k.Agent.words(s.e.placeOf(k))); err != nil {
		s.codes.drop(code)
		page.Error = uiUpper(err.Error())
		put(w, 500, page)
		return
	}
	page.Step, page.To = "on", a.sends(s.site().Address, "code", code)
	put(w, 200, page)
}

// letIn makes the code that the app turns into tokens, for an account of this person
// or a new one.
func (s *web) letIn(r *http.Request, me, do string, a allowAsk) (string, APIKey, error) {
	var k APIKey
	if do == "new" {
		g, err := postedRights(r.PostForm)
		if err == nil && (g.Logs || g.Settings || g.Full) {
			if p, ok := s.e.cfg.Settings.Config().Person(me); !ok || !p.Owner {
				err = errors.New("only an owner can give an agent the record, settings or full access")
			}
		}
		if err != nil {
			return "", k, err
		}
		if _, k, err = s.keys.addAgent(me, r.PostForm.Get("name"), g); err != nil {
			return "", k, err
		}
		// Nobody is shown its link, so nobody can use it.
		if k, err = s.keys.change(func(x APIKey) bool { return x.ID == k.ID }, func(x *APIKey) error { x.Link, x.LinkEnds = "", ""; return nil }); err != nil {
			return "", k, err
		}
	} else {
		var ok bool
		if k, ok = s.keys.has(r.PostForm.Get("account")); !ok || k.Agent == nil || k.Person != me {
			return "", APIKey{}, errors.New("choose an account")
		}
	}
	code := newSecret("zo_")
	s.codes.put(code, givenCode{ask: a, account: k.ID, person: me, ends: time.Now().Add(grantLasts)})
	return code, k, nil
}

// givenCode is kept in memory only: it lasts two minutes.
type givenCode struct {
	ask             allowAsk
	account, person string
	ends            time.Time
	used            string // the sign-in that came of it
}

type givenCodes struct {
	mu sync.Mutex
	m  map[string]givenCode
}

func (c *givenCodes) put(code string, g givenCode) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[string]givenCode{}
	}
	for k, x := range c.m {
		if time.Now().After(x.ends) {
			delete(c.m, k)
		}
	}
	c.m[keyHash(code)] = g
}

func (c *givenCodes) drop(code string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.m, keyHash(code))
}

// oauthPublic answers what an app asks by itself. None of it takes a cookie or a key.
func (s *web) oauthPublic(w http.ResponseWriter, r *http.Request, addr string) {
	at := s.site().Address
	if !s.signsIn(r) {
		refuse(w, 404, "sign-in for apps is not on at this address")
		return
	}
	p := r.URL.Path
	post := r.Method == "POST"
	switch {
	case !post && (p == protectedDoc || p == protectedDoc+mcpPath):
		reply(w, 200, map[string]any{"resource": at + mcpPath, "authorization_servers": []string{at}, "bearer_methods_supported": []string{"header"}, "resource_name": s.app})
	case !post && p == serverDoc:
		reply(w, 200, map[string]any{"issuer": at, "authorization_endpoint": at + "/allow", "token_endpoint": at + oauthPath + "token",
			"registration_endpoint": at + oauthPath + "register", "revocation_endpoint": at + oauthPath + "revoke",
			"response_types_supported": []string{"code"}, "response_modes_supported": []string{"query"}, "grant_types_supported": []string{"authorization_code", "refresh_token"},
			"code_challenge_methods_supported": []string{"S256"}, "token_endpoint_auth_methods_supported": []string{"none"},
			"revocation_endpoint_auth_methods_supported": []string{"none"}, "authorization_response_iss_parameter_supported": true})
	case post && p == oauthPath+"register":
		s.register(w, r)
	case post && p == oauthPath+"token":
		s.giveToken(w, r, addr)
	case post && p == oauthPath+"revoke":
		if f, ok := oauthForm(w, r); ok {
			s.signedOut(f.Get("token"))
			reply(w, 200, struct{}{}) // the same answer whether it was there or not
		}
	case strings.HasPrefix(p, oauthPath) && !post:
		refuse(w, 405, "use POST")
	default:
		refuse(w, 404, "there is nothing here")
	}
}

func oauthNo(w http.ResponseWriter, what, why string) {
	reply(w, 400, map[string]string{"error": what, "error_description": why})
}

func oauthForm(w http.ResponseWriter, r *http.Request) (url.Values, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if t, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); t != "application/x-www-form-urlencoded" || r.ParseForm() != nil {
		oauthNo(w, "invalid_request", "send a form (application/x-www-form-urlencoded)")
		return nil, false
	}
	return r.PostForm, true // not what is in the address: that ends up in logs
}

func (s *web) register(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name string   `json:"client_name"`
		Back []string `json:"redirect_uris"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in) != nil {
		oauthNo(w, "invalid_client_metadata", "send JSON")
		return
	}
	c := client{in.Name, in.Back}
	if err := c.check(); err != nil {
		oauthNo(w, "invalid_redirect_uri", err.Error())
		return
	}
	reply(w, 201, map[string]any{"client_id": c.id(), "client_id_issued_at": time.Now().Unix(), "client_name": c.Name, "redirect_uris": c.Back,
		"grant_types": []string{"authorization_code", "refresh_token"}, "response_types": []string{"code"}, "token_endpoint_auth_method": "none"})
}

func (s *web) giveToken(w http.ResponseWriter, r *http.Request, addr string) {
	f, ok := oauthForm(w, r)
	if !ok {
		return
	}
	if err := s.thisResource(f["resource"]); err != nil {
		oauthNo(w, "invalid_target", err.Error())
		return
	}
	var access, refresh string
	var err error
	switch f.Get("grant_type") {
	case "authorization_code":
		access, refresh, err = s.redeemCode(f, addr)
	case "refresh_token":
		access, refresh, err = s.keys.renew(f.Get("refresh_token"), f.Get("client_id"))
	default:
		oauthNo(w, "unsupported_grant_type", "use authorization_code or refresh_token")
		return
	}
	switch {
	case errors.Is(err, errGrant):
		s.wrong.take(addr, wrongKeys, keyWindow)
		oauthNo(w, "invalid_grant", err.Error())
	case err != nil:
		reply(w, 500, map[string]string{"error": "server_error", "error_description": "that could not be written down; try again"})
	default:
		reply(w, 200, map[string]any{"access_token": access, "token_type": "Bearer", "expires_in": int(accessLasts.Seconds()), "refresh_token": refresh})
	}
}

func (s *web) redeemCode(f url.Values, addr string) (access, refresh string, err error) {
	h := keyHash(f.Get("code"))
	s.codes.mu.Lock()
	defer s.codes.mu.Unlock()
	g, there := s.codes.m[h]
	proof := sha256.Sum256([]byte(f.Get("code_verifier")))
	switch {
	case !there || time.Now().After(g.ends):
		return "", "", errGrant
	case g.used != "": // somebody else has it too, so whoever came first is out as well
		s.keys.signOut(func(k APIKey) bool { return k.ID == g.account }, g.used)
		delete(s.codes.m, h)
		return "", "", errGrant
	case f.Get("client_id") != g.ask.id || f.Get("redirect_uri") != g.ask.back || !same(base64.RawURLEncoding.EncodeToString(proof[:]), g.ask.challenge):
		delete(s.codes.m, h)
		return "", "", errGrant
	}
	access, refresh, id, err := s.keys.signIn(g.person, g.account, g.ask)
	if err != nil {
		return "", "", err
	}
	g.used = id
	s.codes.m[h] = g
	return access, refresh, nil
}

func (s *web) signedOut(token string) {
	h := keyHash(token)
	for _, k := range s.keys.list(func(k APIKey) bool { return k.Agent != nil }) {
		for _, x := range k.SignIns {
			if slices.ContainsFunc(x.Tokens, func(t Token) bool { return same(t.Hash, h) }) {
				if _, _, err := s.keys.signOut(func(o APIKey) bool { return o.ID == k.ID }, x.ID); err == nil {
					s.e.noteChange(k.Person, "%s signed out of the account of the agent %s", x.App, k.Name)
				}
				return
			}
		}
	}
}

// challenge says how to get in, for a key that is missing or no longer good.
func (s *web) challenge(w http.ResponseWriter, r *http.Request, old bool) {
	how := "Bearer"
	if s.signsIn(r) {
		how = fmt.Sprintf(`Bearer resource_metadata="%s%s%s"`, s.site().Address, protectedDoc, mcpPath)
		if old {
			how += `, error="invalid_token"`
		}
	}
	w.Header().Set("WWW-Authenticate", how)
}

// The part of the key file that is about sign-ins.

// pair adds a new access and refresh token.
func (x *SignIn) pair() (access, refresh string) {
	now := time.Now()
	access, refresh = newSecret("zt_"), newSecret("zr_")
	x.Tokens = slices.DeleteFunc(x.Tokens, func(t Token) bool { return !t.Refresh && now.After(at(t.Ends).Add(24*time.Hour)) })
	x.Tokens = append(x.Tokens, Token{Hash: keyHash(access), Ends: stamp(now.Add(accessLasts))}, Token{Hash: keyHash(refresh), Ends: stamp(now.Add(refreshLasts)), Refresh: true})
	x.Tokens = x.Tokens[max(0, len(x.Tokens)-tokensMost):]
	return access, refresh
}

func (k *keyStore) signIn(person, id string, a allowAsk) (access, refresh, sid string, err error) {
	raw := make([]byte, 8)
	rand.Read(raw)
	x := SignIn{ID: hex.EncodeToString(raw), App: a.Name, Back: a.where(), Client: keyHash(a.id), Made: stamp(time.Now())}
	access, refresh = x.pair()
	_, err = k.change(func(o APIKey) bool { return o.ID == id && o.Person == person && !o.Agent.over(time.Now()) }, func(o *APIKey) error {
		o.SignIns = append(slices.Clone(o.SignIns), x)
		o.SignIns = o.SignIns[max(0, len(o.SignIns)-signInsMost):]
		o.Used = stamp(time.Now())
		return nil
	})
	if errors.Is(err, errNoAgent) {
		err = errGrant
	}
	return access, refresh, x.ID, err
}

// renew exchanges a refresh token. The old one is spent. If it turns up again later,
// two have it, and nobody can say which is the right one: the sign-in ends.
func (k *keyStore) renew(token, clientID string) (access, refresh string, err error) {
	h, now, ended := keyHash(token), time.Now(), false
	is := func(t Token) bool { return t.Refresh && same(t.Hash, h) }
	_, err = k.change(func(o APIKey) bool {
		return !o.Agent.over(now) && slices.ContainsFunc(o.SignIns, func(x SignIn) bool { return x.Client == keyHash(clientID) && slices.ContainsFunc(x.Tokens, is) })
	}, func(o *APIKey) error {
		o.SignIns = slices.Clone(o.SignIns)
		i := slices.IndexFunc(o.SignIns, func(x SignIn) bool { return slices.ContainsFunc(x.Tokens, is) })
		x := &o.SignIns[i]
		x.Tokens = slices.Clone(x.Tokens)
		t := &x.Tokens[slices.IndexFunc(x.Tokens, is)]
		switch late := now.After(at(t.Ends)); {
		case late && t.Spent:
			o.SignIns, ended = slices.Delete(o.SignIns, i, i+1), true
			return nil
		case late:
			return errGrant
		case !t.Spent:
			t.Spent, t.Ends = true, stamp(now.Add(refreshGrace))
		}
		access, refresh = x.pair()
		return nil
	})
	if ended || errors.Is(err, errNoAgent) {
		return "", "", errGrant
	}
	return access, refresh, err
}

func (k *keyStore) signOut(may func(APIKey) bool, sid string) (app string, x APIKey, err error) {
	x, err = k.change(may, func(o *APIKey) error {
		i := slices.IndexFunc(o.SignIns, func(x SignIn) bool { return x.ID == sid })
		if i < 0 {
			return errSignIn
		}
		app = o.SignIns[i].App
		o.SignIns = slices.Delete(slices.Clone(o.SignIns), i, i+1)
		return nil
	})
	return app, x, err
}

// opens: the hash is of a token that lets in now, or did until not long ago.
func (x APIKey) opens(h string, now time.Time) (yes, old bool) {
	for _, s := range x.SignIns {
		for _, t := range s.Tokens {
			if !t.Refresh && same(t.Hash, h) {
				ok := now.Before(at(t.Ends))
				return ok, !ok
			}
		}
	}
	return false, false
}
