// Package mock stands in for Apple, Google and Discord in tests. It checks what a
// real one would: the client, the address to return to, PKCE and Apple's signed
// secret.
package mock

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

var b64 = base64.RawURLEncoding

// Person is who signs in next.
type Person struct {
	ID, Email, Name string
	Verified        bool
	Private         bool // Apple: the address is one it made up
}

// Service is all three at once, below /apple, /google and /discord.
type Service struct {
	Base     string // its own address
	Client   string // what it knows this install as
	Back     string // where it may send people; "" for anywhere
	Secret   string // of Google and Discord
	AppleKey *ecdsa.PublicKey
	Claims   func(map[string]any) // changes an identity before it is signed, to make a bad one
	Alg      string               // written in the head instead of RS256
	Sign     *rsa.PrivateKey      // signs instead of the published key

	mu    sync.Mutex
	who   map[string]Person
	codes map[string]grant
	key   *rsa.PrivateKey
}

type grant struct {
	v   url.Values
	who Person
}

func New(client, secret string) *Service {
	k, _ := rsa.GenerateKey(rand.Reader, 2048)
	return &Service{Client: client, Secret: secret, who: map[string]Person{}, codes: map[string]grant{}, key: k}
}

// Is sets who is signed in at a service.
func (s *Service) Is(kind string, p Person) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.who[kind] = p
}

func reply(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func (s *Service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	kind, what, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	switch what {
	case "is": // for browser tests: /apple/is?id=…&email=…
		q := r.URL.Query()
		s.who[kind] = Person{q.Get("id"), q.Get("email"), q.Get("name"), q.Get("verified") != "no", q.Get("private") == "yes"}
	case "auth":
		q := r.URL.Query()
		if q.Get("client_id") != s.Client || s.Back != "" && !strings.HasPrefix(q.Get("redirect_uri"), s.Back) {
			http.Error(w, "invalid client", 400)
			return
		}
		if kind != "apple" && q.Get("code_challenge_method") != "S256" || kind == "apple" && q.Get("response_mode") != "form_post" {
			http.Error(w, "invalid request", 400)
			return
		}
		out := url.Values{"state": {q.Get("state")}}
		if p, ok := s.who[kind]; !ok {
			out.Set("error", map[string]string{"apple": "user_cancelled_authorize"}[kind])
			if kind != "apple" {
				out.Set("error", "access_denied")
			}
		} else {
			code := rand.Text()
			s.codes[code] = grant{q, p}
			out.Set("code", code)
			if kind == "apple" && p.Name != "" {
				b, _ := json.Marshal(map[string]any{"name": map[string]string{"firstName": p.Name}, "email": p.Email})
				out.Set("user", string(b))
			}
		}
		if kind != "apple" {
			http.Redirect(w, r, q.Get("redirect_uri")+"?"+out.Encode(), http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprintf(w, `<form method="post" action="%s">`, html.EscapeString(q.Get("redirect_uri")))
		for k := range out {
			fmt.Fprintf(w, `<input type="hidden" name="%s" value="%s">`, k, html.EscapeString(out.Get(k)))
		}
		fmt.Fprint(w, `<button>Go on</button></form><script>document.forms[0].submit()</script>`)
	case "token":
		r.ParseForm()
		g, ok := s.codes[r.PostForm.Get("code")]
		delete(s.codes, r.PostForm.Get("code"))
		h := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
		good := r.PostForm.Get("client_secret") == s.Secret && b64.EncodeToString(h[:]) == g.v.Get("code_challenge")
		if kind == "apple" {
			good = s.apple(r.PostForm.Get("client_secret"))
		}
		if !good {
			reply(w, 400, map[string]string{"error": "invalid_client"})
			return
		}
		if !ok || r.PostForm.Get("redirect_uri") != g.v.Get("redirect_uri") || r.PostForm.Get("client_id") != s.Client {
			reply(w, 400, map[string]string{"error": "invalid_grant"})
			return
		}
		if kind == "discord" {
			access := rand.Text()
			s.codes[access] = g
			reply(w, 200, map[string]string{"access_token": access, "token_type": "Bearer"})
			return
		}
		c := map[string]any{"iss": s.Base + "/" + kind, "aud": s.Client, "sub": g.who.ID, "email": g.who.Email, "email_verified": g.who.Verified, "is_private_email": g.who.Private,
			"nonce": g.v.Get("nonce"), "iat": time.Now().Unix(), "exp": time.Now().Add(10 * time.Minute).Unix()}
		if kind == "google" {
			c["name"] = g.who.Name
		}
		if s.Claims != nil {
			s.Claims(c)
		}
		reply(w, 200, map[string]string{"id_token": s.jwt(c), "access_token": "x"})
	case "me":
		g, ok := s.codes[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
		if !ok {
			reply(w, 401, map[string]string{"message": "401: Unauthorized"})
			return
		}
		reply(w, 200, map[string]any{"id": g.who.ID, "username": g.who.Name, "global_name": g.who.Name, "email": g.who.Email, "verified": g.who.Verified})
	case "keys":
		reply(w, 200, map[string]any{"keys": []map[string]string{{"kty": "RSA", "kid": "one", "use": "sig", "alg": "RS256",
			"n": b64.EncodeToString(s.key.N.Bytes()), "e": b64.EncodeToString(big.NewInt(int64(s.key.E)).Bytes())}}})
	default:
		http.NotFound(w, r)
	}
}

func (s *Service) jwt(c map[string]any) string {
	alg, k := "RS256", s.key
	if s.Alg != "" {
		alg = s.Alg
	}
	if s.Sign != nil {
		k = s.Sign
	}
	h, _ := json.Marshal(map[string]string{"alg": alg, "kid": "one"})
	b, _ := json.Marshal(c)
	text := b64.EncodeToString(h) + "." + b64.EncodeToString(b)
	sum := sha256.Sum256([]byte(text))
	sig, _ := rsa.SignPKCS1v15(rand.Reader, k, crypto.SHA256, sum[:])
	return text + "." + b64.EncodeToString(sig)
}

// apple checks the secret an install signs for itself.
func (s *Service) apple(secret string) bool {
	p := strings.Split(secret, ".")
	if len(p) != 3 || s.AppleKey == nil {
		return false
	}
	sig, _ := b64.DecodeString(p[2])
	b, _ := b64.DecodeString(p[1])
	var c struct {
		Iss, Aud, Sub string
		Iat, Exp      int64
	}
	json.Unmarshal(b, &c)
	h := sha256.Sum256([]byte(p[0] + "." + p[1]))
	now := time.Now().Unix()
	return len(sig) == 64 && ecdsa.Verify(s.AppleKey, h[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) &&
		c.Iss == "TEAM123456" && c.Aud == s.Base+"/apple" && c.Sub == s.Client && c.Iat <= now+5 && c.Exp > now && c.Exp-c.Iat < 15777000
}
