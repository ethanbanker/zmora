package hand

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"zmora/internal/core"
)

const testKey = "k3y+with/odd=letters"

func TestAPathCannotLeadOutOfItsAccount(t *testing.T) {
	base, err := AccountBase("https://api.example.com/v1", false)
	if err != nil {
		t.Fatal(err)
	}
	for in, want := range map[string]string{
		"/me":                           "https://api.example.com/v1/me",
		"/a?q=x%20y":                    "https://api.example.com/v1/a?q=x%20y",
		"/a#there":                      "https://api.example.com/v1/a",
		"https://api.example.com/v1/me": "https://api.example.com/v1/me",
	} {
		if got, err := below(base, in); err != nil || got != want {
			t.Errorf("%s: %q, %v", in, got, err)
		}
	}
	for _, in := range []string{"", "me", "//evil.example/x", "https://evil.example/", "https://api.example.com/v2/x", "https://api.example.com/v1evil", "https://api.example.com/v1@evil.example/",
		"/../admin", "/a/../../admin", "/%2e%2e/admin", "/..%2fadmin", "/a/..\\..\\admin", "@evil.example/", ".evil.example/", "/\n/x"} {
		if got, err := below(base, in); err == nil {
			t.Errorf("%q was let through as %s", in, got)
		}
	}
	for _, in := range []string{"http://api.example.com", "ftp://x", "https://", "https://a:b@x.example", "https://x.example/?a=b", "https://x.example/a/../b", "javascript:alert(1)"} {
		if _, err := AccountBase(in, false); err == nil {
			t.Errorf("%q was taken as an address", in)
		}
	}
}

func FuzzBelow(f *testing.F) {
	for _, s := range []string{"/x", "//h", "/%2e%2e/", "https://api.example.com/v1/a", "/a?b#c", "/\\h"} {
		f.Add(s)
	}
	base, _ := AccountBase("https://api.example.com/v1", false)
	f.Fuzz(func(t *testing.T, s string) {
		got, err := below(base, s)
		if err != nil {
			return
		}
		u, err := url.Parse(got)
		if err != nil || u.Host != "api.example.com" || u.Scheme != "https" || u.User != nil || !strings.HasPrefix(u.Path, "/v1") || dots(u.Path) ||
			(len(u.Path) > 3 && u.Path[3] != '/') {
			t.Fatalf("%q became %q", s, got)
		}
	})
}

func TestAKeyGoesOnlyWhereItBelongs(t *testing.T) {
	elsewhere := 0
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { elsewhere++ }))
	defer other.Close()
	outside := 0
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/away":
			http.Redirect(w, r, other.URL+"/api/x", 302)
		case "/api/up":
			http.Redirect(w, r, "/admin", 302)
		case "/api/near":
			http.Redirect(w, r, "/api/me", 302)
		case "/api/me":
			key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			quoted, _ := json.Marshal(key)
			w.Write([]byte("you are " + key + " " + string(quoted) + " " + url.QueryEscape(key) + " " + base64.StdEncoding.EncodeToString([]byte(key))))
		default:
			outside++
		}
	}))
	defer site.Close()
	base, _ := AccountBase(site.URL+"/api", true)
	a := Account{Secret: testKey, Header: "Authorization", Prefix: "Bearer ", Local: true}
	get := func(a Account, path string) (int, string, error) {
		to, err := below(base, path)
		if err != nil {
			t.Fatal(err)
		}
		status, _, b, err := callAccount(context.Background(), a, base, "GET", to, "")
		return status, string(b), err
	}
	for _, p := range []string{"/away", "/up"} {
		if status, _, err := get(a, p); err != nil || status != 302 {
			t.Errorf("%s: %d, %v", p, status, err)
		}
	}
	if elsewhere+outside != 0 {
		t.Errorf("the key went along to another place (%d) or above its own (%d)", elsewhere, outside)
	}
	status, body, err := get(a, "/near")
	if err != nil || status != 200 || strings.Count(body, "[key hidden]") != 4 || strings.Contains(body, testKey) {
		t.Errorf("%d %v: %s", status, err, body)
	}
	// Without an owner's word that it is at home, a private address is not called.
	a.Local = false
	if _, _, err := get(a, "/me"); err == nil {
		t.Error("a private address was called")
	}
	if err := atHome("", "93.184.216.34:443", nil); err == nil {
		t.Error("a key for home would go out on the internet")
	}
}

func TestReadingAnAccountOnlyReads(t *testing.T) {
	var got []string
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { got = append(got, r.Method) }))
	defer site.Close()
	tools := core.AccountTools("x", "X", site.URL, "", true)
	run := func(tool core.Tool, input string) (string, error) {
		req := NewRequest(tool.Name, tool.Class, tool.Command, json.RawMessage(input))
		req.Account = &Account{Secret: testKey, Header: "X-Key", Local: true}
		f, _, err := account(req)
		if err != nil {
			return "", err
		}
		var out strings.Builder
		f(context.Background(), &out, func() bool { return false })
		return out.String(), nil
	}
	if out, err := run(tools[0], `{"path":"/a","method":"DELETE","body":"x"}`); err != nil || !strings.HasPrefix(out, "HTTP 200 OK") {
		t.Errorf("%q %v", out, err)
	}
	if _, err := run(tools[1], `{"path":"/a","method":"GET"}`); err == nil {
		t.Error("the tool that sends took GET")
	}
	if _, err := run(tools[1], `{"path":"/a","method":"delete"}`); err != nil {
		t.Error(err)
	}
	if strings.Join(got, " ") != "GET DELETE" {
		t.Errorf("the service saw %v", got)
	}
	req := NewRequest(tools[0].Name, tools[0].Class, tools[0].Command, json.RawMessage(`{"path":"/a"}`))
	if _, _, err := account(req); err == nil {
		t.Error("it ran without a key")
	}
}
