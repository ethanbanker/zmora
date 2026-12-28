// Package push sends Web Push messages: RFC 8030 (delivery), 8291 (encryption)
// and 8292 (who sends it). The push service of the phone or browser carries the
// message and cannot read it.
package push

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Subscription is what a browser hands out for one device.
type Subscription struct {
	Endpoint string `json:"endpoint"`
	Keys     struct {
		P256dh string `json:"p256dh"`
		Auth   string `json:"auth"`
	} `json:"keys"`
}

// Message is one notice on its way to a device.
type Message struct {
	Body    []byte
	TTL     time.Duration // how long the service keeps it for a phone that is off
	Urgent  bool
	Subject string // who to contact about the sender, as mailto: or https:
}

const maxBody = 3000 // the services take 4 KB, encrypted

// ErrGone means the device ended the subscription; it never works again.
var ErrGone = errors.New("this device no longer takes notices")

var b64 = base64.RawURLEncoding

// services are who runs push for the browsers. An endpoint comes from a browser,
// so anything else would let it point this machine at an address of its choice.
var services = []string{"push.apple.com", "fcm.googleapis.com", "push.services.mozilla.com", "notify.windows.com"}

// Check refuses a subscription that no push service handed out.
func (s Subscription) Check() error {
	u, err := url.Parse(s.Endpoint)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || len(s.Endpoint) > 2000 {
		return errors.New("that is not a push address")
	}
	known := false
	for _, h := range services {
		known = known || u.Hostname() == h || strings.HasSuffix(u.Hostname(), "."+h)
	}
	if !known {
		return fmt.Errorf("%q is not a push service this knows", u.Hostname())
	}
	_, _, err = s.keys()
	return err
}

// Service is the host that carries messages to this device.
func (s Subscription) Service() string {
	u, _ := url.Parse(s.Endpoint)
	if u == nil {
		return ""
	}
	return u.Hostname()
}

func (s Subscription) keys() (*ecdh.PublicKey, []byte, error) {
	raw, err := decode(s.Keys.P256dh)
	if err != nil {
		return nil, nil, errors.New("the device's key cannot be read")
	}
	pub, err := ecdh.P256().NewPublicKey(raw)
	if err != nil {
		return nil, nil, errors.New("the device's key cannot be read")
	}
	auth, err := decode(s.Keys.Auth)
	if err != nil || len(auth) != 16 {
		return nil, nil, errors.New("the device's secret cannot be read")
	}
	return pub, auth, nil
}

func decode(s string) ([]byte, error) { return b64.DecodeString(strings.TrimRight(s, "=")) }

// Key is what the services know this install by. A device is bound to it.
type Key struct{ k *ecdsa.PrivateKey }

func NewKey() (Key, error) {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	return Key{k}, err
}

// Text is the private key, to be kept. ParseKey reads it.
func (k Key) Text() (string, error) {
	b, err := k.k.Bytes()
	return b64.EncodeToString(b), err
}

func ParseKey(s string) (Key, error) {
	b, err := b64.DecodeString(s)
	if err != nil {
		return Key{}, err
	}
	k, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), b)
	return Key{k}, err
}

// Public is the half a browser asks for when it subscribes.
func (k Key) Public() string {
	b, err := k.k.PublicKey.Bytes()
	if err != nil {
		return ""
	}
	return b64.EncodeToString(b)
}

// token signs who sends this, for one service and at most a day.
func (k Key) token(aud, sub string, now time.Time) (string, error) {
	claims, err := json.Marshal(map[string]any{"aud": aud, "exp": now.Add(12 * time.Hour).Unix(), "sub": sub})
	if err != nil {
		return "", err
	}
	text := b64.EncodeToString([]byte(`{"typ":"JWT","alg":"ES256"}`)) + "." + b64.EncodeToString(claims)
	sum := sha256.Sum256([]byte(text))
	r, s, err := ecdsa.Sign(rand.Reader, k.k, sum[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return text + "." + b64.EncodeToString(sig), nil
}

// verify is token's other half, for tests.
func (k Key) verify(token string) bool {
	i := strings.LastIndexByte(token, '.')
	sig, err := b64.DecodeString(token[i+1:])
	if err != nil || len(sig) != 64 {
		return false
	}
	sum := sha256.Sum256([]byte(token[:i]))
	return ecdsa.Verify(&k.k.PublicKey, sum[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:]))
}

// Send hands a message to the device's service. Taken by the service is not yet
// seen by a person: the phone may be off.
func Send(ctx context.Context, c *http.Client, k Key, s Subscription, m Message) error {
	if len(m.Body) > maxBody {
		return errors.New("the notice is too long to send")
	}
	me, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return err
	}
	body, err := seal(s, me, salt, m.Body)
	if err != nil {
		return err
	}
	u, err := url.Parse(s.Endpoint)
	if err != nil {
		return errors.New("that is not a push address")
	}
	jwt, err := k.token(u.Scheme+"://"+u.Host, m.Subject, time.Now())
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", s.Endpoint, bytes.NewReader(body))
	if err != nil {
		return errors.New("that is not a push address")
	}
	req.Header.Set("Authorization", "vapid t="+jwt+", k="+k.Public())
	req.Header.Set("Content-Encoding", "aes128gcm")
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("TTL", strconv.Itoa(int(m.TTL.Seconds())))
	req.Header.Set("Urgency", map[bool]string{true: "high", false: "normal"}[m.Urgent])
	res, err := c.Do(req)
	if err != nil {
		var e *url.Error
		if errors.As(err, &e) {
			err = e.Err // the outer one names the address, which is a secret
		}
		return fmt.Errorf("%s could not be reached: %w", u.Hostname(), err)
	}
	defer res.Body.Close()
	why, _ := io.ReadAll(io.LimitReader(res.Body, 300))
	switch {
	case res.StatusCode < 300:
		return nil
	case res.StatusCode == 404 || res.StatusCode == 410:
		return ErrGone
	}
	return fmt.Errorf("%s answered %d %s", u.Hostname(), res.StatusCode, strings.Join(strings.Fields(string(why)), " "))
}

// seal encrypts for one device, as one record of RFC 8188.
func seal(s Subscription, me *ecdh.PrivateKey, salt, text []byte) ([]byte, error) {
	pub, auth, err := s.keys()
	if err != nil {
		return nil, err
	}
	shared, err := me.ECDH(pub)
	if err != nil {
		return nil, err
	}
	mine := me.PublicKey().Bytes()
	info := "WebPush: info\x00" + string(pub.Bytes()) + string(mine)
	ikm, err := hkdf.Key(sha256.New, shared, auth, info, 32)
	if err != nil {
		return nil, err
	}
	cek, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aes128gcm\x00", 16)
	if err != nil {
		return nil, err
	}
	nonce, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00", 12)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(cek)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	head := append([]byte{}, salt...)
	head = binary.BigEndian.AppendUint32(head, 4096)
	head = append(append(head, byte(len(mine))), mine...)
	return gcm.Seal(head, nonce, append(append([]byte{}, text...), 2), nil), nil
}
