package model

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSiteAddresses(t *testing.T) {
	for in, want := range map[string]string{
		"zmora.example.com": "https://zmora.example.com", "https://Zmora.Example.com/": "https://zmora.example.com",
		"https://a.example.com:443": "https://a.example.com", "https://a.example.com:8443": "https://a.example.com:8443",
		"http://localhost:7000": "http://localhost:7000", "": "",
		"http://a.example.com": "!", "https://10.0.0.5": "!", "https://box": "!", "https://a.example.com/x": "!", "https://u@a.example.com": "!",
		"https://[::1]": "!", "javascript:alert(1)": "!", "https://a.example.com?x": "!",
	} {
		if got, err := SiteAddress(in); err == nil && got != want || err != nil && want != "!" {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
}

func TestServiceSecretsStayWithTheKeys(t *testing.T) {
	dir := t.TempDir()
	file, keys := filepath.Join(dir, "config.json"), filepath.Join(dir, "keys.json")
	r, err := Open(file, keys)
	if err != nil {
		t.Fatal(err)
	}
	if r.SetSSO(Service{Kind: "discord", ID: "1"}, "") == nil {
		t.Error("taken without a secret")
	}
	if err := r.SetSSO(Service{Kind: "discord", ID: "1"}, "s3cret-value"); err != nil {
		t.Fatal(err)
	}
	if len(r.SSO()) != 0 {
		t.Error("usable without an address")
	}
	if err := r.SetSite("zmora.example.com", false); err != nil {
		t.Fatal(err)
	}
	if x := r.SSO(); len(x) != 1 || x[0].Secret != "s3cret-value" || x[0].Back != "https://zmora.example.com/sso/discord/back" {
		t.Errorf("%+v", x)
	}
	b, _ := os.ReadFile(file)
	if strings.Contains(string(b), "s3cret") {
		t.Error("the secret is in the settings")
	}
	if r.SetSSO(Service{Kind: "apple", ID: "a", Team: "TEAM123456", KeyID: "KEY1234567"}, "no key") == nil {
		t.Error("something that is not Apple's key was taken")
	}
	if err := r.DropSSO("discord"); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(keys)
	if strings.Contains(string(b), "s3cret") {
		t.Error("the secret stayed")
	}
	if r.SetSite("", true) == nil {
		t.Error("open without an address")
	}
}
