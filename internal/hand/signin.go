package hand

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Signing in to a connector in a browser, instead of with a key: OAuth 2.1 as MCP asks for
// it. The server says who signs people in for it, Zmora makes itself known there, and the
// person allows it on that page. All of these addresses come from the server, so each is
// held to the same rules as its own, and none may send a call on to another.

// SignIn is what is needed to finish a sign-in and later to renew it. It is kept with the keys.
type SignIn struct {
	Issuer string    `json:"issuer"`
	Auth   string    `json:"auth"` // where the browser goes
	Token  string    `json:"token"`
	Revoke string    `json:"revoke,omitempty"`
	For    string    `json:"for"` // the server a token is for, as it calls itself
	Scope  string    `json:"scope,omitempty"`
	Back   string    `json:"back"`
	ID     string    `json:"id"`
	Secret string    `json:"secret,omitempty"`
	Way    string    `json:"way,omitempty"` // how ID and Secret are sent: none, client_secret_post or client_secret_basic
	SaysIs bool      `json:"says_is,omitempty"`
	Renew  string    `json:"renew,omitempty"`
	Until  time.Time `json:"until,omitzero"` // of the token; zero: it did not say
	Local  bool      `json:"local,omitempty"`

	register string // where Zmora makes itself known; needed once
}

// ErrLapsed: the service does not renew it any more. Its person has to sign in again.
var ErrLapsed = errors.New("the sign-in has ended")

// ErrNotAllowed is somebody changing their mind, not a fault.
var ErrNotAllowed = errors.New("nothing was allowed there, so nothing was connected")

func signAddress(s string, local bool) (*url.URL, error) {
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" || len(s) > 1000 {
		return nil, fmt.Errorf("%.80q is not an address", s)
	}
	if strings.ContainsFunc(u.Host, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return nil, fmt.Errorf("%.80q can be taken for another address", u.Host) // letters that look alike
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && local) {
		return nil, fmt.Errorf("%.80s does not start with https", u.Host)
	}
	return u, nil
}

func signClient(local bool) *http.Client {
	check := publicOnly
	if local {
		check = atHome
	}
	d := &net.Dialer{Timeout: 10 * time.Second, Control: check}
	return &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{DialContext: d.DialContext, DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// signFetch reads a JSON answer. Its errors hold no address, which could have a secret in it.
func signFetch(req *http.Request, local bool, to any) (status int, err error) {
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "zmora/2")
	resp, err := signClient(local).Do(req)
	if err != nil {
		var op *net.OpError
		if errors.As(err, &op) {
			return 0, fmt.Errorf("%s could not be reached: %v", req.URL.Host, op.Err)
		}
		return 0, fmt.Errorf("%s could not be reached", req.URL.Host)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return resp.StatusCode, fmt.Errorf("the answer of %s broke off", req.URL.Host)
	}
	if json.Unmarshal(b, to) != nil {
		return resp.StatusCode, fmt.Errorf("%s answered %d with something that cannot be read", req.URL.Host, resp.StatusCode)
	}
	return resp.StatusCode, nil
}

var challengeRE = regexp.MustCompile(`(?i)\b(resource_metadata|scope)="([^"]*)"|\b(resource_metadata|scope)=([^\s",]+)`)

// challenge asks the server without a key and reads what it says about signing in.
func challenge(ctx context.Context, u *url.URL, local bool) (meta, scope string, err error) {
	m := newWebMCP(Account{Local: local}, u)
	defer m.http.CloseIdleConnections()
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize",
		"params": map[string]any{"protocolVersion": mcpVersion, "capabilities": map[string]any{}, "clientInfo": map[string]string{"name": "zmora", "version": version}}})
	resp, err := m.do(ctx, "POST", b)
	if err != nil {
		return "", "", fmt.Errorf("%s could not be reached", u.Host)
	}
	resp.Body.Close()
	for _, h := range resp.Header.Values("WWW-Authenticate") {
		for _, x := range challengeRE.FindAllStringSubmatch(h, -1) {
			switch v := x[2] + x[4]; strings.ToLower(x[1] + x[3]) {
			case "scope":
				scope = v
			default:
				meta = v
			}
		}
	}
	return meta, scope, nil
}

// FindSignIn asks a connector who signs people in for it, and that one how. The error is for
// a person.
func FindSignIn(ctx context.Context, base string, local bool) (*SignIn, error) {
	u, err := AccountBase(base, local)
	if err != nil {
		return nil, err
	}
	meta, scope, err := challenge(ctx, u, local)
	if err != nil {
		return nil, err
	}
	get := func(s string, to any) error {
		at, err := signAddress(s, local)
		if err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, "GET", at.String(), nil)
		if err != nil {
			return err
		}
		if status, err := signFetch(req, local, to); err != nil || status != 200 {
			return cmp.Or(err, fmt.Errorf("%s answered %d", at.Host, status))
		}
		return nil
	}
	origin := u.Scheme + "://" + u.Host
	tries := []string{meta}
	if meta == "" {
		tries = slices.Compact([]string{origin + "/.well-known/oauth-protected-resource" + strings.TrimSuffix(u.EscapedPath(), "/"), origin + "/.well-known/oauth-protected-resource"})
	}
	var about struct {
		Resource string
		Servers  []string `json:"authorization_servers"`
		Scopes   []string `json:"scopes_supported"`
	}
	for _, t := range tries {
		if err = get(t, &about); err == nil {
			break
		}
	}
	switch {
	case err != nil && meta != "":
		return nil, fmt.Errorf("what %s says about signing in cannot be read: %w", u.Host, err)
	case err != nil: // as servers did before there was such a page
		about.Resource, about.Servers = u.String(), []string{origin}
	case len(about.Servers) == 0:
		return nil, fmt.Errorf("%s does not say where to sign in", u.Host)
	}
	// It may speak for itself and what is below it, not for somebody else.
	r, err := signAddress(about.Resource, local)
	if err != nil || r.Scheme != u.Scheme || !strings.EqualFold(r.Host, u.Host) || !strings.HasPrefix(strings.TrimSuffix(u.Path, "/")+"/", strings.TrimSuffix(r.Path, "/")+"/") {
		return nil, fmt.Errorf("%s says the sign-in is for another address, %.80q", u.Host, about.Resource)
	}
	as, err := signAddress(about.Servers[0], local)
	if err != nil {
		return nil, fmt.Errorf("%s names a place to sign in that cannot be used: %w", u.Host, err)
	}
	var how struct {
		Issuer    string
		Auth      string   `json:"authorization_endpoint"`
		Token     string   `json:"token_endpoint"`
		Register  string   `json:"registration_endpoint"`
		Revoke    string   `json:"revocation_endpoint"`
		Challenge []string `json:"code_challenge_methods_supported"`
		Ways      []string `json:"token_endpoint_auth_methods_supported"`
		Scopes    []string `json:"scopes_supported"`
		SaysIs    bool     `json:"authorization_response_iss_parameter_supported"`
	}
	host, path := as.Scheme+"://"+as.Host, strings.TrimSuffix(as.EscapedPath(), "/")
	for _, t := range slices.Compact([]string{host + "/.well-known/oauth-authorization-server" + path, host + "/.well-known/openid-configuration" + path, host + path + "/.well-known/openid-configuration"}) {
		if err = get(t, &how); err == nil && how.Token != "" {
			break
		}
	}
	switch {
	case err != nil || how.Token == "":
		return nil, fmt.Errorf("%s wants to know who you are, and does not say how to sign in. If it takes a key, make one there and connect with it", u.Host)
	case strings.TrimSuffix(how.Issuer, "/") != strings.TrimSuffix(about.Servers[0], "/"):
		return nil, fmt.Errorf("%s says it is somebody else, %.80q", as.Host, how.Issuer)
	case !slices.Contains(how.Challenge, "S256"):
		return nil, fmt.Errorf("the sign-in at %s is of an old kind that somebody else could finish, so it is not used", as.Host)
	case how.Register == "":
		return nil, fmt.Errorf("%s only lets in programs it knows already. If it takes a key, make one there and connect with it", as.Host)
	}
	s := &SignIn{Issuer: how.Issuer, Auth: how.Auth, Token: how.Token, Revoke: how.Revoke, For: about.Resource, SaysIs: how.SaysIs, Local: local, Scope: scope}
	for _, a := range []string{how.Auth, how.Token, how.Register} {
		if _, err := signAddress(a, local); err != nil {
			return nil, fmt.Errorf("%s names an address that cannot be used: %w", as.Host, err)
		}
	}
	if _, err := signAddress(s.Revoke, local); err != nil {
		s.Revoke = ""
	}
	if s.Scope == "" {
		s.Scope = strings.Join(about.Scopes, " ")
	}
	if s.Scope != "" && slices.Contains(how.Scopes, "offline_access") && !slices.Contains(strings.Fields(s.Scope), "offline_access") {
		s.Scope += " offline_access" // which is how some are asked to let it be renewed
	}
	s.Way = "client_secret_basic" // what goes without saying
	for _, w := range []string{"none", "client_secret_post", "client_secret_basic"} {
		if slices.Contains(how.Ways, w) {
			s.Way = w
			break
		}
	}
	s.register = how.Register
	return s, nil
}

// Register makes Zmora known where people sign in. back is where they are sent afterwards.
func (s *SignIn) Register(ctx context.Context, back string) error {
	s.Back = back
	kind := "web"
	if u, err := url.Parse(back); err == nil && u.Scheme == "http" {
		kind = "native"
	}
	ask := map[string]any{"client_name": "Zmora", "redirect_uris": []string{back}, "grant_types": []string{"authorization_code", "refresh_token"},
		"response_types": []string{"code"}, "token_endpoint_auth_method": s.Way, "application_type": kind}
	if s.Scope != "" {
		ask["scope"] = s.Scope
	}
	b, err := json.Marshal(ask)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", s.register, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	var got struct {
		ID     string `json:"client_id"`
		Secret string `json:"client_secret"`
		Way    string `json:"token_endpoint_auth_method"`
		Error  string
		About  string `json:"error_description"`
	}
	status, err := signFetch(req, s.Local, &got)
	if err != nil {
		return err
	}
	if status >= 300 || got.ID == "" {
		return fmt.Errorf("%s did not let Zmora make itself known (%d %.60q %.160q)", req.URL.Host, status, got.Error, got.About)
	}
	s.ID, s.Secret, s.Way = got.ID, got.Secret, cmp.Or(got.Way, s.Way)
	return nil
}

// Try is one visit to that page, kept until the browser comes back.
type Try struct{ State, Verifier string }

func NewTry() Try { return Try{rand.Text(), rand.Text() + rand.Text()} }

// URL is where the browser goes.
func (s *SignIn) URL(t Try) string {
	u, err := signAddress(s.Auth, s.Local)
	if err != nil {
		return ""
	}
	h := sha256.Sum256([]byte(t.Verifier))
	q := u.Query()
	for k, v := range map[string]string{"response_type": "code", "client_id": s.ID, "redirect_uri": s.Back, "state": t.State, "resource": s.For,
		"code_challenge": base64.RawURLEncoding.EncodeToString(h[:]), "code_challenge_method": "S256"} {
		q.Set(k, v)
	}
	if s.Scope != "" {
		q.Set("scope", s.Scope)
		if strings.Contains(s.Scope, "offline_access") {
			q.Set("prompt", "consent") // without it that is passed over
		}
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// Finish turns what the browser came back with into a token.
func (s *SignIn) Finish(ctx context.Context, t Try, got url.Values) (token string, err error) {
	if t.State == "" || subtle.ConstantTimeCompare([]byte(got.Get("state")), []byte(t.State)) != 1 {
		return "", errors.New("that answer belongs to another try; start again")
	}
	if is := got.Get("iss"); is != s.Issuer && (is != "" || s.SaysIs) {
		return "", errors.New("that answer comes from somebody else than was asked; start again")
	}
	if e := got.Get("error"); e == "access_denied" {
		return "", ErrNotAllowed
	} else if e != "" || got.Get("code") == "" {
		return "", fmt.Errorf("the sign-in was refused: %.80q", e)
	}
	return s.token(ctx, url.Values{"grant_type": {"authorization_code"}, "code": {got.Get("code")}, "redirect_uri": {s.Back}, "code_verifier": {t.Verifier}})
}

// Again gets a new token without the person. After ErrLapsed only they can.
func (s *SignIn) Again(ctx context.Context) (token string, err error) {
	if s.Renew == "" {
		return "", ErrLapsed
	}
	return s.token(ctx, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {s.Renew}})
}

// Old says if the token has to be renewed before it is used.
func (s *SignIn) Old(now time.Time) bool {
	return !s.Until.IsZero() && now.Add(time.Minute).After(s.Until)
}

func (s *SignIn) call(ctx context.Context, to string, v url.Values) (*http.Request, error) {
	if s.Way == "client_secret_basic" && s.Secret != "" {
		v.Del("client_id")
	} else {
		v.Set("client_id", s.ID)
		if s.Secret != "" {
			v.Set("client_secret", s.Secret)
		}
	}
	req, err := http.NewRequestWithContext(ctx, "POST", to, strings.NewReader(v.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if s.Way == "client_secret_basic" && s.Secret != "" {
		req.SetBasicAuth(url.QueryEscape(s.ID), url.QueryEscape(s.Secret))
	}
	return req, nil
}

func (s *SignIn) token(ctx context.Context, v url.Values) (string, error) {
	v.Set("resource", s.For)
	req, err := s.call(ctx, s.Token, v)
	if err != nil {
		return "", err
	}
	var got struct {
		Token string `json:"access_token"`
		Type  string `json:"token_type"`
		Renew string `json:"refresh_token"`
		Lasts any    `json:"expires_in"` // a number, or one written as text
		Error string
	}
	asked := time.Now()
	status, err := signFetch(req, s.Local, &got)
	switch {
	case err != nil:
		return "", err
	case got.Error == "invalid_grant" || got.Error == "invalid_client" || got.Error == "unauthorized_client":
		return "", fmt.Errorf("%w: %s says %.40q", ErrLapsed, req.URL.Host, got.Error)
	case got.Error != "" || status != 200:
		return "", fmt.Errorf("%s did not give a token (%d %.80q)", req.URL.Host, status, got.Error)
	case got.Type != "" && !strings.EqualFold(got.Type, "bearer"):
		return "", fmt.Errorf("%s gave a token of a kind that is not known here, %.40q", req.URL.Host, got.Type)
	case len(got.Token) < 8 || len(got.Token) > 16<<10 || strings.ContainsFunc(got.Token, func(r rune) bool { return r <= ' ' || r > '~' }):
		return "", fmt.Errorf("%s gave a token that cannot be used", req.URL.Host)
	}
	if got.Renew != "" {
		s.Renew = got.Renew
	}
	var lasts float64
	fmt.Sscan(fmt.Sprint(got.Lasts), &lasts)
	switch s.Until = (time.Time{}); {
	case lasts > 0:
		s.Until = asked.Add(time.Duration(min(lasts, 10*365*86400)) * time.Second)
	case s.Renew != "": // it can be renewed, so it ends at some time
		s.Until = asked.Add(time.Hour)
	}
	return got.Token, nil
}

// End makes the sign-in useless at the service as well, if it can do that.
func (s *SignIn) End(ctx context.Context, token string) {
	if s.Revoke == "" {
		return
	}
	for _, x := range []string{s.Renew, token} {
		if x == "" {
			continue
		}
		if req, err := s.call(ctx, s.Revoke, url.Values{"token": {x}}); err == nil {
			if resp, err := signClient(s.Local).Do(req); err == nil {
				resp.Body.Close()
			}
		}
	}
}
