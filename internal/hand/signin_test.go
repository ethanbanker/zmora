package hand

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"zmora/internal/fake"
)

func signSite(t *testing.T, in *fake.SignIn) string {
	site := httptest.NewServer(&fake.WebMCP{SignIn: in})
	t.Cleanup(site.Close)
	return site.URL
}

func TestASignInIsOnlyFoundWhereItIsSafe(t *testing.T) {
	set := func(k string, v any) func(map[string]any) { return func(m map[string]any) { m[k] = v } }
	for name, x := range map[string]struct {
		in  *fake.SignIn
		why string // "" is found
	}{
		"as it should be":       {&fake.SignIn{}, ""},
		"no page about itself":  {&fake.SignIn{Bare: true}, ""},
		"for somebody else":     {&fake.SignIn{About: set("resource", "http://127.0.0.1:1/mcp")}, "for another address"},
		"for another path":      {&fake.SignIn{About: func(m map[string]any) { m["resource"] = m["resource"].(string) + "-other" }}, "for another address"},
		"nowhere to sign in":    {&fake.SignIn{About: set("authorization_servers", []string{})}, "does not say where"},
		"another issuer":        {&fake.SignIn{Change: set("issuer", "https://example.com")}, "somebody else"},
		"no proof of the start": {&fake.SignIn{Change: set("code_challenge_methods_supported", []string{"plain"})}, "old kind"},
		"closed":                {&fake.SignIn{Change: set("registration_endpoint", "")}, "programs it knows"},
		"a script as address":   {&fake.SignIn{Change: set("authorization_endpoint", "javascript:alert(1)")}, "cannot be used"},
		"a file as address":     {&fake.SignIn{Change: set("token_endpoint", "file:///etc/passwd")}, "cannot be used"},
	} {
		s, err := FindSignIn(context.Background(), signSite(t, x.in)+"/mcp", true)
		if x.why == "" && (err != nil || s.Auth == "" || !strings.HasSuffix(s.For, "/mcp")) || x.why != "" && (err == nil || !strings.Contains(err.Error(), x.why)) {
			t.Errorf("%s: %+v %v", name, s, err)
		}
	}
}

// A server on the internet may not have Zmora ask machines at home, or without encryption.
func TestASignInCannotReachIntoTheHomeNetwork(t *testing.T) {
	asked := false
	home := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked = true }))
	defer home.Close()
	s := &SignIn{Issuer: "https://example.com", Token: home.URL + "/token", For: "https://example.com/mcp", Renew: "again"}
	if _, err := s.Again(context.Background()); err == nil || asked {
		t.Errorf("asked %v, %v", asked, err)
	}
	for _, a := range []string{"http://example.com/a", "https://me@example.com/a", "https://example.com/a#b", "//example.com", "javascript:x", "https://ex\u0430mple.com/a"} {
		if _, err := signAddress(a, false); err == nil {
			t.Errorf("%s was taken", a)
		}
	}
}

// What the service sends along must not go on to another address.
func TestASignInFollowsNoRedirect(t *testing.T) {
	asked := false
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked = true }))
	defer other.Close()
	site := httptest.NewServer(http.RedirectHandler(other.URL, http.StatusTemporaryRedirect))
	defer site.Close()
	s := &SignIn{Token: site.URL, Renew: "again-secret", Local: true}
	if _, err := s.Again(context.Background()); err == nil || asked || strings.Contains(err.Error(), "again-secret") {
		t.Errorf("asked %v, %v", asked, err)
	}
}

func TestATokenIsCheckedAndItsEndKnown(t *testing.T) {
	for body, x := range map[string]struct {
		why  string
		ends time.Duration
	}{
		`{"access_token":"good-token","token_type":"bearer","expires_in":120}`: {"", 2 * time.Minute},
		`{"access_token":"good-token","expires_in":"120"}`:                     {"", 2 * time.Minute},
		`{"access_token":"good-token","refresh_token":"new"}`:                  {"", time.Hour},
		`{"access_token":"good-token","expires_in":1e300}`:                     {"", 10 * 365 * 24 * time.Hour},
		`{"access_token":"good-token","token_type":"mac"}`:                     {"not known here", 0},
		`{"access_token":"bad\r\nX-Other: 1"}`:                                 {"cannot be used", 0},
		`{"access_token":""}`:                                                  {"cannot be used", 0},
		`{"error":"temporarily_unavailable"}`:                                  {"did not give a token", 0},
		`not json`:                                                             {"cannot be read", 0},
	} {
		site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(body)) }))
		s := &SignIn{Token: site.URL, Renew: "old", Local: true}
		_, err := s.Again(context.Background())
		site.Close()
		if x.why != "" {
			if err == nil || !strings.Contains(err.Error(), x.why) || !s.Until.IsZero() {
				t.Errorf("%s: %v, until %v", body, err, s.Until)
			}
			continue
		}
		if off := time.Until(s.Until) - x.ends; err != nil || off > time.Second || off < -5*time.Second {
			t.Errorf("%s: %v, until %v", body, err, s.Until)
		}
	}
}

func TestTheAddressToSignInAtKeepsWhatItHad(t *testing.T) {
	s := &SignIn{Auth: "https://example.com/go?tenant=7", ID: "a&b=c", Back: "https://zmora.example.com/accounts/back", For: "https://example.com/mcp", Scope: "read offline_access"}
	u, err := url.Parse(s.URL(NewTry()))
	if q := u.Query(); err != nil || q.Get("tenant") != "7" || q.Get("client_id") != "a&b=c" || q.Get("resource") != s.For || q.Get("prompt") != "consent" || len(q.Get("code_challenge")) != 43 {
		t.Error(u, err)
	}
}
