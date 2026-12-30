package model

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	_ "time/tzdata"

	"zmora/internal/push"
)

func TestQuietHours(t *testing.T) {
	night := &Notices{From: "22:00", To: "07:00", Zone: "Europe/Warsaw"}
	noon := &Notices{From: "12:00", To: "13:30", Zone: "Europe/Warsaw"}
	for _, c := range []struct {
		q        *Notices
		at, want string
	}{
		{night, "2026-01-10T20:59:00Z", ""},                     // 21:59 there
		{night, "2026-01-10T21:00:00Z", "2026-01-11T06:00:00Z"}, // 22:00
		{night, "2026-01-11T03:00:00Z", "2026-01-11T06:00:00Z"},
		{night, "2026-01-11T06:00:00Z", ""},
		{night, "2026-03-28T23:00:00Z", "2026-03-29T05:00:00Z"}, // the clocks go forward that night
		{noon, "2026-01-10T11:00:00Z", "2026-01-10T12:30:00Z"},
		{noon, "2026-01-10T13:00:00Z", ""},
		{nil, "2026-01-10T23:00:00Z", ""},
	} {
		now, _ := time.Parse(time.RFC3339, c.at)
		got := ""
		if u := c.q.QuietUntil(now); !u.IsZero() {
			got = u.UTC().Format(time.RFC3339)
		}
		if got != c.want {
			t.Errorf("%s: until %q, want %q", c.at, got, c.want)
		}
	}
	for _, bad := range []*Notices{{From: "22:00"}, {From: "25:00", To: "07:00", Zone: "UTC"}, {From: "07:00", To: "07:00", Zone: "UTC"}, {From: "22:00", To: "07:00"}, {From: "22:00", To: "07:00", Zone: "Mars/Base"}, {Off: []string{"everything"}}} {
		if bad.check() == nil {
			t.Errorf("accepted %+v", *bad)
		}
	}
}

func TestDevicesKeepTheirAddressWithTheSecrets(t *testing.T) {
	d := t.TempDir()
	if err := os.WriteFile(filepath.Join(d, "config.json"), []byte(`{"people":[{"name":"ada","owner":true},{"name":"ben"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := Open(d+"/config.json", d+"/keys.json")
	if err != nil {
		t.Fatal(err)
	}
	k, err := r.PushKey()
	if err != nil {
		t.Fatal(err)
	}
	var s push.Subscription
	s.Endpoint, s.Keys.Auth = "https://web.push.apple.com/very-secret", "BTBZMqHH6r4Tts7J_aSIgg"
	s.Keys.P256dh = "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4"
	if _, err := r.AddDevice("ada", 7, Device{Name: "iPhone"}, s); err != nil {
		t.Fatal(err)
	}
	id, err := r.AddDevice("ada", 9, Device{Name: "iPhone again"}, s)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(d, "config.json")); strings.Contains(string(b), "very-secret") {
		t.Error("the address is in the configuration, which people share")
	}
	r, err = Open(d+"/config.json", d+"/keys.json")
	if err != nil {
		t.Fatal(err)
	}
	if again, err := r.PushKey(); err != nil || again.Public() != k.Public() {
		t.Error("a new key after a restart cuts off every device", err)
	}
	p, _ := r.Config().Person("ada")
	if len(p.Tell.Devices) != 1 || p.Tell.Devices[0].Name != "iPhone again" || p.Tell.Since != 7 || r.Devices("ada")[id].Endpoint != s.Endpoint || len(r.Devices("ben")) != 0 {
		t.Fatalf("%+v %v", p.Tell, r.Devices("ada"))
	}
	// Rotation: a new address for the same device replaces it in place,
	// keeping the name; ben cannot rotate ada's device onto himself.
	rotated := s
	rotated.Endpoint = "https://web.push.apple.com/rotated-secret"
	bens := rotated
	bens.Endpoint = "https://web.push.apple.com/ben-secret"
	if _, err := r.ReplaceDevice("ben", 9, s.Endpoint, Device{Name: "ben phone"}, bens); err == nil {
		// ben has no such device, so this adds his own; ada's must be untouched.
		if r.Devices("ada")[id].Endpoint != s.Endpoint {
			t.Error("ben rotated ada's device")
		}
	}
	again, err := r.ReplaceDevice("ada", 9, s.Endpoint, Device{Name: "ignored"}, rotated)
	if err != nil || again != id {
		t.Fatalf("rotate: %s %v", again, err)
	}
	if p, _ := r.Config().Person("ada"); len(p.Tell.Devices) != 1 || p.Tell.Devices[0].Name != "iPhone again" ||
		r.Devices("ada")[id].Endpoint != rotated.Endpoint {
		t.Fatalf("after rotation %+v %v", p.Tell, r.Devices("ada"))
	}
	if err := r.RemoveDevice("ben", id, 9); err == nil {
		t.Error("ben removed ada's device")
	}
	if err := r.RemoveDevice("ada", id, 9); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(d, "keys.json")); strings.Contains(string(b), "rotated-secret") {
		t.Error("kept the address of a removed device")
	}
}

func TestNtfyAddresses(t *testing.T) {
	for at, want := range map[string]string{
		"https://ntfy.sh/long-name":         "all",
		" ntfy.sh/long-name ":               "all",
		"https://ntfy.example.org/x":        "owner",
		"http://10.0.0.5:8080/x":            "owner",
		"http://ntfy.sh/x":                  "",
		"http://ntfy.example.org/x":         "",
		"https://ntfy.sh/":                  "",
		"https://ntfy.sh/a/b":               "",
		"https://ntfy.sh/x?auth=1":          "",
		"https://ntfy.sh@evil.example/x":    "",
		"https://ntfy.sh.evil.example/long": "owner",
	} {
		_, _, any := NtfyAddress(at, false)
		_, _, own := NtfyAddress(at, true)
		got := map[[2]bool]string{{true, true}: "all", {false, true}: "owner"}[[2]bool{any == nil, own == nil}]
		if got != want {
			t.Errorf("%s: %q, want %q", at, got, want)
		}
	}
}
