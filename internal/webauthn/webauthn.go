// Package webauthn checks passkeys: that a new one was made for this site just now,
// and that a sign-in was signed by a known one. It follows the W3C's Web
// Authentication, level 3, sections 7.1 and 7.2, without attestation: which make of
// authenticator somebody uses is not asked, and not believed.
package webauthn

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
)

// Algorithms by their COSE numbers, in the order they are asked for.
var Algorithms = []int{-7, -8, -257}

// Site is where the ceremony takes place.
type Site struct {
	RP     string // the domain a passkey belongs to
	Origin string // scheme, host and port of the page
}

// Key is a passkey as it is kept. Nothing in it is secret.
type Key struct {
	ID     []byte
	Public []byte // SubjectPublicKeyInfo
	Count  uint32 // of signatures; always 0 for passkeys that are synchronised
	Synced bool   // it is backed up, such as in a password manager
	Can    bool   // it can be
}

// B64 is how browsers and this server write bytes.
var B64 = base64.RawURLEncoding

const (
	userPresent  = 1 << 0
	userVerified = 1 << 2
	canBackUp    = 1 << 3
	backedUp     = 1 << 4
	hasKey       = 1 << 6
)

// client checks what the browser says it was asked: this kind of ceremony, this
// challenge, on this page and not in a frame of another site.
func client(raw []byte, kind string, challenge []byte, s Site) error {
	var c struct {
		Type, Challenge, Origin, TopOrigin string
		CrossOrigin                        bool
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		return errors.New("the browser's answer cannot be read")
	}
	got, err := B64.DecodeString(c.Challenge)
	switch {
	case c.Type != kind:
		return errors.New("that answers another question")
	case err != nil || len(challenge) < 16 || subtle.ConstantTimeCompare(got, challenge) != 1:
		return errors.New("that answers an older question")
	case c.Origin != s.Origin:
		return fmt.Errorf("it was made on %.80q, not on this page", c.Origin)
	case c.CrossOrigin || c.TopOrigin != "":
		return errors.New("it was made inside a page of another site")
	}
	return nil
}

type authData struct {
	flags byte
	count uint32
	rest  []byte
}

func readAuth(b []byte, s Site) (authData, error) {
	if len(b) < 37 {
		return authData{}, errCBOR
	}
	rp := sha256.Sum256([]byte(s.RP))
	a := authData{b[32], binary.BigEndian.Uint32(b[33:37]), b[37:]}
	switch {
	case !bytes.Equal(b[:32], rp[:]):
		return a, errors.New("that passkey is for another site")
	case a.flags&userPresent == 0 || a.flags&userVerified == 0:
		return a, errors.New("the device did not check that it is you; unlock it with your face, finger or code")
	case a.flags&backedUp != 0 && a.flags&canBackUp == 0:
		return a, errCBOR
	}
	return a, nil
}

// Register checks a new passkey.
func Register(clientData, attestation, challenge []byte, s Site) (Key, error) {
	if err := client(clientData, "webauthn.create", challenge, s); err != nil {
		return Key{}, err
	}
	v, rest, err := decode(attestation, 0)
	m, ok := v.(map[any]any)
	if err != nil || !ok || len(rest) != 0 {
		return Key{}, errCBOR
	}
	raw, _ := m["authData"].([]byte)
	a, err := readAuth(raw, s)
	if err != nil {
		return Key{}, err
	}
	// After the fixed part: the make (16), the id's length (2), the id, the key.
	if a.flags&hasKey == 0 || len(a.rest) < 18 {
		return Key{}, errCBOR
	}
	n := int(binary.BigEndian.Uint16(a.rest[16:18]))
	if n == 0 || n > 1023 || len(a.rest) < 18+n {
		return Key{}, errCBOR
	}
	id := bytes.Clone(a.rest[18 : 18+n])
	cose, _, err := decode(a.rest[18+n:], 0)
	if err != nil {
		return Key{}, err
	}
	pub, err := public(cose)
	if err != nil {
		return Key{}, err
	}
	der, err := x509.MarshalPKIXPublicKey(pub)
	return Key{ID: id, Public: der, Count: a.count, Synced: a.flags&backedUp != 0, Can: a.flags&canBackUp != 0}, err
}

func public(v any) (any, error) {
	m, _ := v.(map[any]any)
	num := func(k int64) int64 { n, _ := m[k].(int64); return n }
	raw := func(k int64) []byte { b, _ := m[k].([]byte); return b }
	switch kty, alg := num(1), num(3); {
	case kty == 2 && alg == -7 && num(-1) == 1 && len(raw(-2)) == 32 && len(raw(-3)) == 32:
		// ParseUncompressedPublicKey refuses a point that is not on the curve.
		return ecdsa.ParseUncompressedPublicKey(elliptic.P256(), append(append([]byte{4}, raw(-2)...), raw(-3)...))
	case kty == 1 && alg == -8 && num(-1) == 6 && len(raw(-2)) == ed25519.PublicKeySize:
		return ed25519.PublicKey(raw(-2)), nil
	case kty == 3 && alg == -257:
		n, e := new(big.Int).SetBytes(raw(-1)), new(big.Int).SetBytes(raw(-2))
		if n.BitLen() < 2048 || n.BitLen() > 4096 || !e.IsInt64() || e.Int64() < 3 || e.Int64() > 1<<31-1 || e.Bit(0) == 0 {
			return nil, errors.New("that passkey's key is too weak")
		}
		return &rsa.PublicKey{N: n, E: int(e.Int64())}, nil
	}
	return nil, errors.New("that kind of passkey is not supported")
}

// Answer is a sign-in as the browser sent it.
type Answer struct {
	ClientData, AuthData, Signature []byte
}

// Check says whether k signed in here, just now, and returns k as it is to be kept.
func Check(k Key, x Answer, challenge []byte, s Site) (Key, error) {
	if err := client(x.ClientData, "webauthn.get", challenge, s); err != nil {
		return k, err
	}
	a, err := readAuth(x.AuthData, s)
	if err != nil {
		return k, err
	}
	pub, err := x509.ParsePKIXPublicKey(k.Public)
	if err != nil {
		return k, err
	}
	h := sha256.Sum256(x.ClientData)
	signed := append(bytes.Clone(x.AuthData), h[:]...)
	sum, good := sha256.Sum256(signed), false
	switch pub := pub.(type) {
	case *ecdsa.PublicKey:
		good = ecdsa.VerifyASN1(pub, sum[:], x.Signature)
	case ed25519.PublicKey:
		good = ed25519.Verify(pub, signed, x.Signature)
	case *rsa.PublicKey:
		good = rsa.VerifyPKCS1v15(pub, crypto.SHA256, sum[:], x.Signature) == nil
	}
	if !good {
		return k, errors.New("the signature is not from that passkey")
	}
	// A count that does not go up means that somebody has a copy.
	if (a.count != 0 || k.Count != 0) && a.count <= k.Count {
		return k, errors.New("that passkey may have been copied, so it was refused; use another one and remove it")
	}
	k.Count, k.Synced = a.count, a.flags&backedUp != 0
	return k, nil
}
