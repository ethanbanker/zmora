package push

import (
	"context"
	"crypto/ecdh"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// The example of RFC 8291, section 5.
func TestSealMatchesTheStandard(t *testing.T) {
	raw := func(s string) []byte {
		b, err := decode(s)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	me, err := ecdh.P256().NewPrivateKey(raw("yfWPiYE-n46HLnH0KqZOF1fJJU3MYrct3AELtAQ-oRw"))
	if err != nil {
		t.Fatal(err)
	}
	var s Subscription
	s.Keys.P256dh = "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4"
	s.Keys.Auth = "BTBZMqHH6r4Tts7J_aSIgg"
	got, err := seal(s, me, raw("DGv6ra1nlYgDCS1FRnbzlw"), []byte("When I grow up, I want to be a watermelon"))
	if err != nil {
		t.Fatal(err)
	}
	const want = "DGv6ra1nlYgDCS1FRnbzlwAAEABBBP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A_yl95bQpu6cVPTpK4Mqgkf1CXztLVBSt2Ks3oZwbuwXPXLWyouBWLVWGNWQexSgSxsj_Qulcy4a-fN"
	if b64.EncodeToString(got) != want {
		t.Fatalf("got  %s\nwant %s", b64.EncodeToString(got), want)
	}
}

func TestOnlyPushServicesAreAddresses(t *testing.T) {
	s := Subscription{}
	s.Keys.P256dh = "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4"
	s.Keys.Auth = "BTBZMqHH6r4Tts7J_aSIgg"
	for at, ok := range map[string]bool{
		"https://web.push.apple.com/Qabc":                      true,
		"https://fcm.googleapis.com/fcm/send/x":                true,
		"https://updates.push.services.mozilla.com/wpush/v2/x": true,
		"https://wns2-by3p.notify.windows.com/w/?token=x":      true,
		"http://web.push.apple.com/Q":                          false,
		"https://10.0.0.1/admin":                               false,
		"https://evilpush.apple.com/x":                         false,
		"https://push.apple.com.evil.example/x":                false,
		"https://web.push.apple.com:8443/x":                    false,
		"https://a" + "@web.push.apple.com/x":                  false,
		"":                                                     false,
	} {
		s.Endpoint = at
		if err := s.Check(); (err == nil) != ok {
			t.Errorf("%q: %v", at, err)
		}
	}
	s.Endpoint, s.Keys.P256dh = "https://web.push.apple.com/Q", "BAAA"
	if s.Check() == nil {
		t.Error("a broken key was taken")
	}
}

func TestSendSaysWhoItIsAndWhatWentWrong(t *testing.T) {
	k, err := NewKey()
	if err != nil {
		t.Fatal(err)
	}
	kept, err := k.Text()
	if err != nil {
		t.Fatal(err)
	}
	if again, err := ParseKey(kept); err != nil || again.Public() != k.Public() {
		t.Fatal("the key does not survive being kept", err)
	}
	status := 201
	var h http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h = r.Header.Clone()
		w.WriteHeader(status)
		w.Write([]byte(`{"reason":"BadThing"}`))
	}))
	defer srv.Close()
	s := Subscription{Endpoint: srv.URL + "/secret-address"}
	s.Keys.P256dh = "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4"
	s.Keys.Auth = "BTBZMqHH6r4Tts7J_aSIgg"
	send := func() error {
		return Send(context.Background(), srv.Client(), k, s, Message{Body: []byte("{}"), TTL: time.Hour, Urgent: true, Subject: "https://example.com"})
	}
	if err := send(); err != nil {
		t.Fatal(err)
	}
	token := strings.TrimSuffix(strings.TrimPrefix(h.Get("Authorization"), "vapid t="), ", k="+k.Public())
	if !k.verify(token) || h.Get("TTL") != "3600" || h.Get("Urgency") != "high" || h.Get("Content-Encoding") != "aes128gcm" {
		t.Fatalf("%v", h)
	}
	status = 410
	if err := send(); !errors.Is(err, ErrGone) {
		t.Fatal(err)
	}
	status = 403
	if err := send(); err == nil || !strings.Contains(err.Error(), "BadThing") || strings.Contains(err.Error(), "secret-address") {
		t.Fatal(err)
	}
	srv.Close()
	if err := send(); err == nil || strings.Contains(err.Error(), "secret-address") {
		t.Fatal(err)
	}
}
