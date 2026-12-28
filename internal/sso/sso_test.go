package sso

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"zmora/internal/sso/mock"
)

func setUp(t *testing.T) (*mock.Service, func(kind string) Client) {
	m := mock.New("site.example", "s3cret")
	srv := httptest.NewServer(m)
	m.Base, testBase = srv.URL, srv.URL
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	der, _ := x509.MarshalPKCS8PrivateKey(k)
	p8 := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	m.AppleKey = &k.PublicKey
	t.Cleanup(func() { srv.Close(); testBase = "" })
	return m, func(kind string) Client {
		c := Client{Kind: kind, ID: "site.example", Secret: "s3cret", Back: "https://site.example/login/back/" + kind}
		if kind == Apple {
			c.Secret, c.Team, c.KeyID = p8, "TEAM123456", "KEY1234567"
		}
		return c
	}
}

var hidden = regexp.MustCompile(`name="(\w+)" value="([^"]*)"`)

// visit goes where the browser goes, and returns what comes back.
func visit(t *testing.T, c Client, a Ask) url.Values {
	t.Helper()
	h := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := h.Get(c.URL(a))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if to := resp.Header.Get("Location"); to != "" {
		u, _ := url.Parse(to)
		return u.Query()
	}
	b, _ := io.ReadAll(resp.Body)
	v := url.Values{}
	for _, m := range hidden.FindAllStringSubmatch(string(b), -1) {
		v.Set(m[1], strings.ReplaceAll(m[2], "&#34;", `"`))
	}
	if len(v) == 0 {
		t.Fatal(resp.StatusCode, string(b))
	}
	return v
}

func TestEachServiceSaysWhoItIs(t *testing.T) {
	m, client := setUp(t)
	for _, kind := range Kinds {
		m.Is(kind, mock.Person{ID: "42", Email: "ada@example.com", Name: "Ada", Verified: true})
		c, a := client(kind), NewAsk()
		got := visit(t, c, a)
		who, err := c.Answer(context.Background(), a, got)
		if err != nil || who != (Who{Kind: kind, ID: "42", Email: "ada@example.com", Verified: true, Name: "Ada"}) {
			t.Errorf("%s: %+v %v", kind, who, err)
		}
		if _, err := c.Answer(context.Background(), a, got); err == nil {
			t.Error(kind, "the same answer worked twice")
		}
	}
}

func TestAnswersThatAreRefused(t *testing.T) {
	m, client := setUp(t)
	other, _ := rsa.GenerateKey(rand.Reader, 2048)
	person := mock.Person{ID: "42", Email: "ada@example.com", Verified: true}
	for name, x := range map[string]struct {
		kind, want string
		do         func(c *Client, a *Ask, v url.Values)
	}{
		"another state":        {Google, "another try", func(c *Client, a *Ask, v url.Values) { v.Set("state", "x") }},
		"no state at all":      {Google, "another try", func(c *Client, a *Ask, v url.Values) { v.Del("state"); a.State = "" }},
		"another nonce":        {Google, "another request", func(c *Client, a *Ask, v url.Values) { a.Nonce = "x" }},
		"another verifier":     {Google, "did not accept", func(c *Client, a *Ask, v url.Values) { a.Verifier = "x" }},
		"discord's verifier":   {Discord, "did not accept", func(c *Client, a *Ask, v url.Values) { a.Verifier = "x" }},
		"another secret":       {Discord, "did not accept", func(c *Client, a *Ask, v url.Values) { c.Secret = "x" }},
		"another Apple team":   {Apple, "did not accept", func(c *Client, a *Ask, v url.Values) { c.Team = "OTHER" }},
		"a broken Apple key":   {Apple, "whole .p8", func(c *Client, a *Ask, v url.Values) { c.Secret = "x" }},
		"signed by another":    {Apple, "signature is wrong", func(c *Client, a *Ask, v url.Values) { m.Sign = other }},
		"no signature":         {Apple, "not accepted", func(c *Client, a *Ask, v url.Values) { m.Alg = "none" }},
		"a shared-key one":     {Google, "not accepted", func(c *Client, a *Ask, v url.Values) { m.Alg = "HS256" }},
		"another issuer":       {Apple, "somebody else", claim(m, "iss", "https://evil.example")},
		"for another site":     {Apple, "another site", claim(m, "aud", "other.example")},
		"for several sites":    {Google, "another site", claim(m, "aud", []string{"site.example", "other.example"})},
		"out of date":          {Google, "out of date", claim(m, "exp", time.Now().Add(-time.Hour).Unix())},
		"from the future":      {Google, "out of date", claim(m, "iat", time.Now().Add(time.Hour).Unix())},
		"nobody":               {Google, "did not say who", claim(m, "sub", "")},
		"cancelled":            {Google, "cancelled", func(c *Client, a *Ask, v url.Values) { v.Del("code"); v.Set("error", "access_denied") }},
		"cancelled with Apple": {Apple, "cancelled", func(c *Client, a *Ask, v url.Values) { v.Set("error", "user_cancelled_authorize") }},
	} {
		m.Is(x.kind, person)
		c, a := client(x.kind), NewAsk()
		v := visit(t, c, a)
		x.do(&c, &a, v)
		if who, err := c.Answer(context.Background(), a, v); err == nil || !strings.Contains(err.Error(), x.want) {
			t.Errorf("%s: %+v %v", name, who, err)
		}
		m.Sign, m.Alg, m.Claims = nil, "", nil
	}
}

func claim(m *mock.Service, k string, v any) func(*Client, *Ask, url.Values) {
	return func(*Client, *Ask, url.Values) { m.Claims = func(c map[string]any) { c[k] = v } }
}

// Apple writes true as a text in some answers.
func TestAppleWritesTrueAsText(t *testing.T) {
	m, client := setUp(t)
	m.Is(Apple, mock.Person{ID: "1", Email: "x@" + "privaterelay.appleid.com"})
	m.Claims = func(c map[string]any) { c["email_verified"], c["is_private_email"] = "true", "true" }
	c, a := client(Apple), NewAsk()
	who, err := c.Answer(context.Background(), a, visit(t, c, a))
	if err != nil || !who.Verified || !who.Private {
		t.Error(who, err)
	}
}

// The real services, unless a test build says otherwise.
func TestTheRealAddresses(t *testing.T) {
	for kind, host := range map[string]string{Apple: "https://appleid.apple.com/", Google: "https://accounts.google.com/", Discord: "https://discord.com/"} {
		u := Client{Kind: kind, ID: "x", Back: "https://site.example/b"}.URL(NewAsk())
		if !strings.HasPrefix(u, host) {
			t.Error(u)
		}
	}
}
