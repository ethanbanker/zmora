// Package sso asks Apple, Google or Discord who somebody is. That is all it is for:
// it finds the account or fits an invite, and a passkey is always needed after it.
// Nothing here may let anybody in by itself.
package sso

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

// Kinds in the order they are shown.
var Kinds = []string{Apple, Discord, Google}

const (
	Apple   = "apple"
	Discord = "discord"
	Google  = "google"
)

// Name is what people call it.
func Name(kind string) string {
	return map[string]string{Apple: "Apple", Discord: "Discord", Google: "Google"}[kind]
}

// testBase replaces the services with a mock. Only a build made for a test can set
// it (-ldflags -X); a program that is running cannot be told to.
var testBase string

type service struct {
	issuers           []string
	auth, token, keys string
	me                string // instead of a signed identity: where to ask who it is
	scope             string
	pkce, form        bool // form: the answer comes as a posted form
}

func of(kind string) service {
	s := map[string]service{
		// Apple posts the answer when an e-mail address is asked for. Its published
		// configuration names no PKCE method.
		Apple: {issuers: []string{"https://appleid.apple.com"}, auth: "https://appleid.apple.com/auth/authorize",
			token: "https://appleid.apple.com/auth/token", keys: "https://appleid.apple.com/auth/keys", scope: "openid email name", form: true},
		Google: {issuers: []string{"https://accounts.google.com", "accounts.google.com"}, auth: "https://accounts.google.com/o/oauth2/v2/auth",
			token: "https://oauth2.googleapis.com/token", keys: "https://www.googleapis.com/oauth2/v3/certs", scope: "openid email profile", pkce: true},
		Discord: {auth: "https://discord.com/oauth2/authorize", token: "https://discord.com/api/oauth2/token",
			me: "https://discord.com/api/users/@me", scope: "identify email", pkce: true},
	}[kind]
	if testBase != "" {
		b := testBase + "/" + kind
		s.issuers, s.auth, s.token, s.keys = []string{b}, b+"/auth", b+"/token", b+"/keys"
		if s.me != "" {
			s.me = b + "/me"
		}
	}
	return s
}

// Client is this install as the service knows it.
type Client struct {
	Kind   string
	ID     string // Apple: the Services ID
	Secret string // Apple: the private key file's text
	Team   string // Apple only
	KeyID  string // Apple only
	Back   string // where the answer goes: the whole address
}

// Ask is one request, kept by the browser that made it until the answer comes.
type Ask struct {
	State, Nonce, Verifier string
}

func NewAsk() Ask { return Ask{rand.Text(), rand.Text(), rand.Text() + rand.Text()} }

// Who is what a service says of somebody.
type Who struct {
	Kind     string `json:"kind"`
	ID       string `json:"id"`                 // never changes, unlike the address
	Email    string `json:"email,omitempty"`    // to write to; ID alone says who it is
	Verified bool   `json:"verified,omitempty"` // the address is really theirs
	Private  bool   `json:"private,omitempty"`  // Apple's stand-in for the real one
	Name     string `json:"name,omitempty"`     // a suggestion, not proof of anything
}

// URL is where the browser goes to ask.
func (c Client) URL(a Ask) string {
	s := of(c.Kind)
	v := url.Values{"client_id": {c.ID}, "redirect_uri": {c.Back}, "response_type": {"code"}, "scope": {s.scope}, "state": {a.State}}
	if s.me == "" {
		v.Set("nonce", a.Nonce)
	}
	if s.pkce {
		h := sha256.Sum256([]byte(a.Verifier))
		v.Set("code_challenge", b64.EncodeToString(h[:]))
		v.Set("code_challenge_method", "S256")
	}
	if s.form {
		v.Set("response_mode", "form_post")
	}
	return s.auth + "?" + v.Encode()
}

var b64 = base64.RawURLEncoding

// ErrCancelled is somebody changing their mind, not a fault.
var ErrCancelled = errors.New("the sign-in was cancelled")

// Answer turns what came back into who it is.
func (c Client) Answer(ctx context.Context, a Ask, got url.Values) (Who, error) {
	s, called := of(c.Kind), Name(c.Kind)
	if a.State == "" || subtle.ConstantTimeCompare([]byte(got.Get("state")), []byte(a.State)) != 1 {
		return Who{}, errors.New("that answer belongs to another try; start again")
	}
	if e := got.Get("error"); e == "access_denied" || e == "user_cancelled_authorize" {
		return Who{}, ErrCancelled
	} else if e != "" || got.Get("code") == "" {
		return Who{}, fmt.Errorf("%s refused: %.80q", called, e)
	}
	secret, err := c.Password(time.Now())
	if err != nil {
		return Who{}, err
	}
	v := url.Values{"grant_type": {"authorization_code"}, "code": {got.Get("code")}, "redirect_uri": {c.Back}, "client_id": {c.ID}, "client_secret": {secret}}
	if s.pkce {
		v.Set("code_verifier", a.Verifier)
	}
	var t struct {
		ID     string `json:"id_token"`
		Access string `json:"access_token"`
		Error  string `json:"error"`
	}
	req, err := http.NewRequestWithContext(ctx, "POST", s.token, strings.NewReader(v.Encode()))
	if err != nil {
		return Who{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if err := fetch(req, &t); t.Error != "" {
		return Who{}, fmt.Errorf("%s did not accept this site's keys: %.80q. Whoever runs this has to look at them", called, t.Error)
	} else if err != nil {
		return Who{}, fmt.Errorf("%s: %w", called, err)
	}
	if s.me != "" {
		return discord(ctx, s, t.Access)
	}
	w, err := identity(ctx, s, c, a.Nonce, t.ID, time.Now())
	if err != nil {
		return Who{}, fmt.Errorf("%s: %w", called, err)
	}
	if c.Kind == Apple { // sent once, the first time, and not signed
		var u struct {
			Name struct{ FirstName, LastName string }
		}
		json.Unmarshal([]byte(got.Get("user")), &u)
		w.Name = strings.TrimSpace(u.Name.FirstName + " " + u.Name.LastName)
	}
	return w, nil
}

// Discord's own way of saying who it is, straight from it.
func discord(ctx context.Context, s service, access string) (Who, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", s.me, nil)
	if err != nil {
		return Who{}, err
	}
	req.Header.Set("Authorization", "Bearer "+access)
	var u struct {
		ID, Email, Username string
		Global              string `json:"global_name"`
		Verified            bool
	}
	if err := fetch(req, &u); err != nil {
		return Who{}, fmt.Errorf("Discord: %w", err)
	}
	if u.ID == "" {
		return Who{}, errors.New("Discord did not say who it is")
	}
	if u.Global == "" {
		u.Global = u.Username
	}
	return Who{Kind: Discord, ID: u.ID, Email: u.Email, Verified: u.Verified, Name: u.Global}, nil
}

var client = &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
	return errors.New("it sent this elsewhere") // a secret must not follow
}}

func fetch(req *http.Request, to any) error {
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return errors.New("it could not be reached") // the error could hold the address with a secret
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, to); err != nil {
		return fmt.Errorf("it answered %d with something that cannot be read", resp.StatusCode)
	}
	if resp.StatusCode != 200 {
		return fmt.Errorf("it answered %d", resp.StatusCode)
	}
	return nil
}

// Password is what this install proves itself with. Apple wants one signed with a
// key, made anew each time; it accepts none older than six months.
func (c Client) Password(now time.Time) (string, error) {
	if c.Kind != Apple {
		return c.Secret, nil
	}
	key, err := AppleKey(c.Secret)
	if err != nil {
		return "", err
	}
	part := func(v any) string { b, _ := json.Marshal(v); return b64.EncodeToString(b) }
	aud := "https://appleid.apple.com"
	if testBase != "" {
		aud = of(Apple).issuers[0]
	}
	text := part(map[string]string{"alg": "ES256", "kid": c.KeyID}) + "." +
		part(map[string]any{"iss": c.Team, "iat": now.Unix(), "exp": now.Add(5 * time.Minute).Unix(), "aud": aud, "sub": c.ID})
	h := sha256.Sum256([]byte(text))
	r, s, err := ecdsa.Sign(rand.Reader, key, h[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return text + "." + b64.EncodeToString(sig), nil
}

// AppleKey reads the .p8 file Apple gives.
func AppleKey(text string) (*ecdsa.PrivateKey, error) {
	bad := errors.New("that is not Apple's private key: paste the whole .p8 file, with its first and last line")
	b, _ := pem.Decode([]byte(strings.TrimSpace(text)))
	if b == nil {
		return nil, bad
	}
	k, err := x509.ParsePKCS8PrivateKey(b.Bytes)
	if key, ok := k.(*ecdsa.PrivateKey); err == nil && ok && key.Curve.Params().BitSize == 256 {
		return key, nil
	}
	return nil, bad
}

// identity checks a signed identity: by the service, for this install, for this
// request, and still good.
func identity(ctx context.Context, s service, c Client, nonce, token string, now time.Time) (Who, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return Who{}, errors.New("it did not say who it is")
	}
	var head struct{ Alg, Kid string }
	var x struct {
		Iss, Sub, Azp, Nonce, Email, Name string
		Aud                               one
		Exp, Iat                          float64
		Verified                          yes `json:"email_verified"`
		Private                           yes `json:"is_private_email"`
	}
	h, err1 := b64.DecodeString(parts[0])
	body, err2 := b64.DecodeString(parts[1])
	sig, err3 := b64.DecodeString(parts[2])
	if errors.Join(err1, err2, err3, json.Unmarshal(h, &head), json.Unmarshal(body, &x)) != nil {
		return Who{}, errors.New("what it said cannot be read")
	}
	if head.Alg != "RS256" { // never as the token itself likes
		return Who{}, fmt.Errorf("it signed in a way that is not accepted: %.20q", head.Alg)
	}
	key, err := keyOf(ctx, s.keys, head.Kid)
	if err != nil {
		return Who{}, err
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	t := float64(now.Unix())
	switch {
	case rsa.VerifyPKCS1v15(key, crypto.SHA256, sum[:], sig) != nil:
		return Who{}, errors.New("the signature is wrong")
	case !slices.Contains(s.issuers, x.Iss):
		return Who{}, errors.New("somebody else signed it")
	case !slices.Contains(x.Aud, c.ID) || len(x.Aud) > 1 && x.Azp != c.ID:
		return Who{}, errors.New("it was meant for another site")
	case x.Exp < t-60 || x.Iat > t+300:
		return Who{}, errors.New("it is out of date; check this machine's clock")
	case nonce == "" || subtle.ConstantTimeCompare([]byte(x.Nonce), []byte(nonce)) != 1:
		return Who{}, errors.New("it answers another request")
	case x.Sub == "":
		return Who{}, errors.New("it did not say who it is")
	}
	return Who{Kind: c.Kind, ID: x.Sub, Email: x.Email, Verified: bool(x.Verified), Private: bool(x.Private) || Relay(x.Email), Name: x.Name}, nil
}

// Relay tells an address Apple made up to hide the real one. It is good for writing
// to, and says nothing about who somebody is.
func Relay(email string) bool {
	_, at, _ := strings.Cut(strings.ToLower(strings.TrimSpace(email)), "@")
	return at == "privaterelay.appleid.com" || at == "private.icloud.com"
}

// one is a text or a list of them.
type one []string

func (o *one) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) == nil {
		*o = one{s}
		return nil
	}
	return json.Unmarshal(b, (*[]string)(o))
}

// yes is true, or "true" as Apple sometimes writes it.
type yes bool

func (y *yes) UnmarshalJSON(b []byte) error {
	*y = yes(string(b) == "true" || string(b) == `"true"`)
	return nil
}

// The services' public keys, by address, and when they were fetched.
var keys = struct {
	sync.Mutex
	by map[string]*keySet
}{by: map[string]*keySet{}}

type keySet struct {
	keys map[string]*rsa.PublicKey
	at   time.Time
}

const (
	keysLast  = 12 * time.Hour
	keysAgain = time.Minute // at most this often for a name nobody knows
)

func keyOf(ctx context.Context, from, kid string) (*rsa.PublicKey, error) {
	keys.Lock()
	defer keys.Unlock()
	set := keys.by[from]
	if set != nil && (set.keys[kid] != nil && time.Since(set.at) < keysLast) {
		return set.keys[kid], nil
	}
	if set == nil || time.Since(set.at) > keysAgain {
		req, err := http.NewRequestWithContext(ctx, "GET", from, nil)
		if err != nil {
			return nil, err
		}
		var in struct {
			Keys []struct{ Kty, Kid, N, E string }
		}
		if err := fetch(req, &in); err != nil {
			return nil, fmt.Errorf("its keys: %w", err)
		}
		set = &keySet{map[string]*rsa.PublicKey{}, time.Now()}
		for _, k := range in.Keys {
			n, err1 := b64.DecodeString(k.N)
			e, err2 := b64.DecodeString(k.E)
			if k.Kty != "RSA" || err1 != nil || err2 != nil || len(n) < 256 || len(e) > 4 {
				continue
			}
			set.keys[k.Kid] = &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
		}
		keys.by[from] = set
	}
	if k := set.keys[kid]; k != nil {
		return k, nil
	}
	return nil, errors.New("it signed with a key it does not publish")
}
