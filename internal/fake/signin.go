package fake

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

// SignIn is the sign-in of a scripted MCP server: it signs in everybody who comes to
// /authorize. A token works until Expire, and what renews it works once.
type SignIn struct {
	Bare   bool                 // as before there was a page about the server itself
	Lasts  int                  // seconds, as it says; 0 says nothing
	Change func(map[string]any) // changes what it says about how to sign in
	About  func(map[string]any) // and about the server
	Refuse bool                 // the person says no
	Slow   time.Duration        // before it answers about a token

	mu      sync.Mutex
	n       int
	clients map[string]string // and where each may be sent back to
	codes   map[string]url.Values
	good    map[string]bool // tokens
	renews  map[string]bool
	asked   []string
}

func (s *SignIn) Expire()    { s.mu.Lock(); s.good = nil; s.mu.Unlock() }
func (s *SignIn) ForgetAll() { s.mu.Lock(); s.good, s.renews = nil, nil; s.mu.Unlock() }

// Asked lists what was wanted of it, without secrets.
func (s *SignIn) Asked() []string { s.mu.Lock(); defer s.mu.Unlock(); return slices.Clone(s.asked) }

// Good counts the tokens that work, and what still renews one.
func (s *SignIn) Good() (tokens, renews int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.good), len(s.renews)
}

func (s *SignIn) serve(w http.ResponseWriter, r *http.Request) bool {
	if r.URL.Path == "/token" {
		time.Sleep(s.Slow)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	me := "http://" + r.Host
	say := func(code int, v any) bool {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		json.NewEncoder(w).Encode(v)
		return true
	}
	no := func(why string) bool { return say(400, map[string]string{"error": why}) }
	r.ParseForm()
	switch p := r.URL.Path; {
	case strings.HasPrefix(p, "/.well-known/oauth-protected-resource"):
		if s.Bare {
			http.NotFound(w, r)
			return true
		}
		about := map[string]any{"resource": me + "/mcp", "authorization_servers": []string{me}, "scopes_supported": []string{"look", "order"}}
		if s.About != nil {
			s.About(about)
		}
		return say(200, about)
	case strings.HasPrefix(p, "/.well-known/"):
		how := map[string]any{"issuer": me, "authorization_endpoint": me + "/authorize?as=person", "token_endpoint": me + "/token", "registration_endpoint": me + "/register",
			"revocation_endpoint": me + "/revoke", "code_challenge_methods_supported": []string{"S256"}, "token_endpoint_auth_methods_supported": []string{"none"},
			"authorization_response_iss_parameter_supported": true}
		if s.Change != nil {
			s.Change(how)
		}
		return say(200, how)
	case p == "/register":
		var c struct {
			Back []string `json:"redirect_uris"`
		}
		if json.NewDecoder(r.Body).Decode(&c) != nil || len(c.Back) != 1 {
			return no("invalid_client_metadata")
		}
		if s.clients == nil {
			s.clients = map[string]string{}
		}
		id := fmt.Sprint("client-", len(s.clients)+1)
		s.clients[id] = c.Back[0]
		s.asked = append(s.asked, "register")
		return say(201, map[string]string{"client_id": id, "token_endpoint_auth_method": "none"})
	case p == "/authorize":
		q := r.URL.Query()
		if back := s.clients[q.Get("client_id")]; back == "" || back != q.Get("redirect_uri") || q.Get("code_challenge_method") != "S256" || q.Get("resource") != me+"/mcp" || q.Get("as") != "person" {
			return no("invalid_request")
		}
		out := url.Values{"state": q["state"], "iss": {me}}
		if s.asked = append(s.asked, "authorize "+q.Get("scope")); s.Refuse {
			out.Set("error", "access_denied")
		} else {
			if s.codes == nil {
				s.codes = map[string]url.Values{}
			}
			s.n++
			code := fmt.Sprint("code-", s.n)
			s.codes[code] = q
			out.Set("code", code)
		}
		http.Redirect(w, r, q.Get("redirect_uri")+"?"+out.Encode(), http.StatusFound)
		return true
	case p == "/token":
		f := r.PostForm
		s.asked = append(s.asked, "token "+f.Get("grant_type"))
		switch f.Get("grant_type") {
		case "authorization_code":
			q, ok := s.codes[f.Get("code")]
			delete(s.codes, f.Get("code"))
			h := sha256.Sum256([]byte(f.Get("code_verifier")))
			if !ok || base64.RawURLEncoding.EncodeToString(h[:]) != q.Get("code_challenge") || f.Get("client_id") != q.Get("client_id") || f.Get("redirect_uri") != q.Get("redirect_uri") {
				return no("invalid_grant")
			}
		case "refresh_token":
			if !s.renews[f.Get("refresh_token")] || s.clients[f.Get("client_id")] == "" {
				return no("invalid_grant")
			}
			delete(s.renews, f.Get("refresh_token"))
		default:
			return no("unsupported_grant_type")
		}
		if f.Get("resource") != me+"/mcp" {
			return no("invalid_target")
		}
		if s.good == nil {
			s.good = map[string]bool{}
		}
		if s.renews == nil {
			s.renews = map[string]bool{}
		}
		s.n++
		t, again := fmt.Sprintf("signed-%d-8f41c2e97ab35d60", s.n), fmt.Sprintf("again-%d-8f41c2e97ab35d60", s.n)
		s.good[t], s.renews[again] = true, true
		out := map[string]any{"access_token": t, "refresh_token": again, "token_type": "Bearer"}
		if s.Lasts != 0 {
			out["expires_in"] = s.Lasts
		}
		return say(200, out)
	case p == "/revoke":
		t := r.PostForm.Get("token")
		delete(s.good, t)
		delete(s.renews, t)
		s.asked = append(s.asked, "revoke")
		return true
	}
	if t, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); !ok || !s.good[t] {
		about := ""
		if !s.Bare {
			about = `, resource_metadata="` + me + `/.well-known/oauth-protected-resource/mcp"`
		}
		w.Header().Set("WWW-Authenticate", `Bearer realm="OAuth"`+about)
		http.Error(w, "who are you", 401)
		return true
	}
	return false
}
