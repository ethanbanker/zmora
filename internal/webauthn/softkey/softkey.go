// Package softkey is an authenticator in software, for tests only.
package softkey

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"math/big"
)

// Key is a passkey with its private half.
type Key struct {
	ID    []byte
	Priv  crypto.Signer
	Flags byte
	Count uint32
}

var b64 = base64.RawURLEncoding

// New makes one: alg is -7, -8 or -257.
func New(alg int) *Key {
	k := &Key{ID: make([]byte, 16), Flags: 0x1d}
	rand.Read(k.ID)
	switch alg {
	case -7:
		k.Priv, _ = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	case -8:
		_, k.Priv, _ = ed25519.GenerateKey(rand.Reader)
	case -257:
		k.Priv, _ = rsa.GenerateKey(rand.Reader, 2048)
	}
	return k
}

// Client is what a browser says of a ceremony.
func Client(kind string, challenge []byte, origin string) []byte {
	b, _ := json.Marshal(map[string]any{"type": kind, "challenge": b64.EncodeToString(challenge), "origin": origin, "crossOrigin": false})
	return b
}

func head(major byte, n int) []byte {
	switch {
	case n < 24:
		return []byte{major<<5 | byte(n)}
	case n < 256:
		return []byte{major<<5 | 24, byte(n)}
	}
	return binary.BigEndian.AppendUint16([]byte{major<<5 | 25}, uint16(n))
}

func num(n int) []byte {
	if n < 0 {
		return head(1, -1-n)
	}
	return head(0, n)
}
func bytes(b []byte) []byte { return append(head(2, len(b)), b...) }
func text(s string) []byte  { return append(head(3, len(s)), s...) }
func table(kv ...[]byte) []byte {
	out := head(5, len(kv)/2)
	for _, x := range kv {
		out = append(out, x...)
	}
	return out
}

func (k *Key) cose() []byte {
	switch p := k.Priv.Public().(type) {
	case *ecdsa.PublicKey:
		b, _ := p.Bytes()
		return table(num(1), num(2), num(3), num(-7), num(-1), num(1), num(-2), bytes(b[1:33]), num(-3), bytes(b[33:]))
	case ed25519.PublicKey:
		return table(num(1), num(1), num(3), num(-8), num(-1), num(6), num(-2), bytes(p))
	case *rsa.PublicKey:
		return table(num(1), num(3), num(3), num(-257), num(-1), bytes(p.N.Bytes()), num(-2), bytes(big.NewInt(int64(p.E)).Bytes()))
	}
	return nil
}

func (k *Key) auth(rp string, flags byte) []byte {
	h := sha256.Sum256([]byte(rp))
	return binary.BigEndian.AppendUint32(append(h[:], flags), k.Count)
}

// Create is the attestation object of a new passkey.
func (k *Key) Create(rp string) []byte {
	a := append(k.auth(rp, k.Flags|0x40), make([]byte, 16)...)
	a = binary.BigEndian.AppendUint16(a, uint16(len(k.ID)))
	a = append(append(a, k.ID...), k.cose()...)
	return table(text("fmt"), text("none"), text("attStmt"), table(), text("authData"), bytes(a))
}

// Sign is a sign-in: the authenticator's data and the signature over it.
func (k *Key) Sign(rp string, client []byte) (auth, sig []byte) {
	auth = k.auth(rp, k.Flags)
	h := sha256.Sum256(client)
	signed := append(append([]byte{}, auth...), h[:]...)
	if _, plain := k.Priv.(ed25519.PrivateKey); plain {
		sig, _ = k.Priv.Sign(rand.Reader, signed, crypto.Hash(0))
		return auth, sig
	}
	sum := sha256.Sum256(signed)
	sig, _ = k.Priv.Sign(rand.Reader, sum[:], crypto.SHA256)
	return auth, sig
}
