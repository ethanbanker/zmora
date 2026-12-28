package webauthn

import (
	"crypto/rand"
	"strings"
	"testing"

	"zmora/internal/webauthn/softkey"
)

var here = Site{RP: "zmora.example", Origin: "https://zmora.example"}

func ask() []byte { b := make([]byte, 32); rand.Read(b); return b }

func made(t *testing.T, k *softkey.Key) Key {
	t.Helper()
	ch := ask()
	got, err := Register(softkey.Client("webauthn.create", ch, here.Origin), k.Create(here.RP), ch, here)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestAPasskeyOfEachKindSignsIn(t *testing.T) {
	for _, alg := range Algorithms {
		soft := softkey.New(alg)
		k := made(t, soft)
		if !k.Synced || !k.Can {
			t.Error("not seen as synchronised")
		}
		ch := ask()
		c := softkey.Client("webauthn.get", ch, here.Origin)
		a, sig := soft.Sign(here.RP, c)
		if _, err := Check(k, Answer{c, a, sig}, ch, here); err != nil {
			t.Error(alg, err)
		}
		// Any change to what was signed is noticed.
		a[33] ^= 1
		if _, err := Check(k, Answer{c, a, sig}, ch, here); err == nil {
			t.Error(alg, "a changed answer was believed")
		}
	}
}

func TestARegistrationIsRefused(t *testing.T) {
	ch := ask()
	good := softkey.New(-7)
	unverified := softkey.New(-7)
	unverified.Flags = 0x19
	absent := softkey.New(-7)
	absent.Flags = 0x1c
	framed := []byte(strings.Replace(string(softkey.Client("webauthn.create", ch, here.Origin)), `"crossOrigin":false`, `"crossOrigin":true`, 1))
	for name, x := range map[string]struct {
		client, att []byte
		want        string
	}{
		"another challenge":   {softkey.Client("webauthn.create", ask(), here.Origin), good.Create(here.RP), "older question"},
		"another page":        {softkey.Client("webauthn.create", ch, "https://zmora.example.evil"), good.Create(here.RP), "not on this page"},
		"plain http":          {softkey.Client("webauthn.create", ch, "http://zmora.example"), good.Create(here.RP), "not on this page"},
		"a sign-in":           {softkey.Client("webauthn.get", ch, here.Origin), good.Create(here.RP), "another question"},
		"another site's key":  {softkey.Client("webauthn.create", ch, here.Origin), good.Create("evil.example"), "another site"},
		"in a frame":          {framed, good.Create(here.RP), "inside a page"},
		"no face or finger":   {softkey.Client("webauthn.create", ch, here.Origin), unverified.Create(here.RP), "check that it is you"},
		"nobody there":        {softkey.Client("webauthn.create", ch, here.Origin), absent.Create(here.RP), "check that it is you"},
		"cut short":           {softkey.Client("webauthn.create", ch, here.Origin), good.Create(here.RP)[:90], "cannot be read"},
		"something behind it": {softkey.Client("webauthn.create", ch, here.Origin), append(good.Create(here.RP), 0), "cannot be read"},
		"nothing":             {nil, nil, "cannot be read"},
	} {
		if _, err := Register(x.client, x.att, ch, here); err == nil || !strings.Contains(err.Error(), x.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := Register(softkey.Client("webauthn.create", nil, here.Origin), good.Create(here.RP), nil, here); err == nil {
		t.Error("an empty challenge was accepted")
	}
}

func TestASignInIsRefused(t *testing.T) {
	soft, other := softkey.New(-7), softkey.New(-7)
	soft.Count = 5
	k, ch := made(t, soft), ask()
	c := softkey.Client("webauthn.get", ch, here.Origin)
	sign := func(s *softkey.Key, rp string, c []byte) Answer { a, sig := s.Sign(rp, c); return Answer{c, a, sig} }
	try := func(name, want string, x Answer) {
		t.Helper()
		if _, err := Check(k, x, ch, here); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	try("the same count", "copied", sign(soft, here.RP, c))
	soft.Count = 6
	try("another key", "not from that passkey", sign(other, here.RP, c))
	try("another site", "another site", sign(soft, "evil.example", c))
	try("an old challenge", "older question", sign(soft, here.RP, softkey.Client("webauthn.get", ask(), here.Origin)))
	try("a registration", "another question", sign(soft, here.RP, softkey.Client("webauthn.create", ch, here.Origin)))
	try("another page", "not on this page", sign(soft, here.RP, softkey.Client("webauthn.get", ch, "https://evil.example")))
	soft.Flags = 0x19
	try("no face or finger", "check that it is you", sign(soft, here.RP, c))
	soft.Flags = 0x1d
	next, err := Check(k, sign(soft, here.RP, c), ch, here)
	if err != nil || next.Count != 6 {
		t.Error(err, next.Count)
	}
}

// What a stranger sends must never do more than be refused.
func FuzzDecode(f *testing.F) {
	f.Add(softkey.New(-7).Create("a"))
	f.Add([]byte{0xbf, 0xff})
	f.Add([]byte{0x9b, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff})
	f.Fuzz(func(t *testing.T, b []byte) {
		decode(b, 0)
		ch := make([]byte, 32)
		Register(softkey.Client("webauthn.create", ch, here.Origin), b, ch, here)
	})
}
