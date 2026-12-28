package main

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"html"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

const appBack = "https://app.example.com/api/mcp/auth_callback"

// webApp is an app on the internet that knows one address and finds the rest itself.
type webApp struct {
	*person
	id, authorize, tokens string
	verifier              string
}

func (a *webApp) call(method, path, body string, header ...string) (int, http.Header, map[string]any) {
	a.r.t.Helper()
	q, _ := http.NewRequest(method, strings.TrimPrefix(path, " "), strings.NewReader(body))
	for i := 0; i < len(header); i += 2 {
		q.Header.Set(header[i], header[i+1])
	}
	res, err := a.c.Do(q)
	if err != nil {
		a.r.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	var x map[string]any
	json.Unmarshal(b, &x)
	return res.StatusCode, res.Header, x
}

func (a *webApp) form(kv ...string) (int, map[string]any) {
	a.r.t.Helper()
	v := url.Values{}
	for i := 0; i < len(kv); i += 2 {
		v.Set(kv[i], kv[i+1])
	}
	code, _, x := a.call("POST", a.tokens, v.Encode(), "Content-Type", "application/x-www-form-urlencoded")
	return code, x
}

func (a *webApp) tools(token string) int {
	a.r.t.Helper()
	code, _, _ := a.call("POST", a.base+"/api/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"my_account","arguments":{}}}`, "Content-Type", "application/json", "Accept", "application/json, text/event-stream", "Authorization", "Bearer "+token)
	return code
}

// finds does what a connector does when it is given the address alone.
func (a *webApp) finds() {
	t := a.r.t
	t.Helper()
	code, h, _ := a.call("POST", a.base+"/api/mcp", "{}")
	m := regexp.MustCompile(`resource_metadata="([^"]+)"`).FindStringSubmatch(h.Get("WWW-Authenticate"))
	if code != 401 || m == nil {
		t.Fatalf("%d %v", code, h)
	}
	_, _, x := a.call("GET", m[1], "")
	if x["resource"] != a.base+"/api/mcp" {
		t.Fatalf("%v", x)
	}
	_, _, s := a.call("GET", x["authorization_servers"].([]any)[0].(string)+"/.well-known/oauth-authorization-server", "")
	if s["issuer"] != a.base {
		t.Fatalf("%v", s)
	}
	a.authorize, a.tokens = s["authorization_endpoint"].(string), s["token_endpoint"].(string)
	code, _, c := a.call("POST", s["registration_endpoint"].(string), `{"client_name":"Duet <b>","redirect_uris":["`+appBack+`"],"token_endpoint_auth_method":"none","scope":"x"}`, "Content-Type", "application/json")
	if code != 201 {
		t.Fatalf("%d %v", code, c)
	}
	a.id, a.verifier = c["client_id"].(string), strings.Repeat("v3rif-", 9)
}

func (a *webApp) asks(change ...string) string {
	h := sha256.Sum256([]byte(a.verifier))
	v := url.Values{"response_type": {"code"}, "client_id": {a.id}, "redirect_uri": {appBack}, "state": {"st&te"}, "code_challenge": {base64.RawURLEncoding.EncodeToString(h[:])},
		"code_challenge_method": {"S256"}, "resource": {a.base + "/api/mcp"}}
	for i := 0; i < len(change); i += 2 {
		v.Set(change[i], change[i+1])
	}
	return strings.TrimPrefix(a.authorize, a.base) + "?" + v.Encode()
}

var goOn = regexp.MustCompile(`href="([^"]+)" data-go`)

// sentBack reads where a page sends the browser.
func sentBack(t *testing.T, page string) url.Values {
	t.Helper()
	m := goOn.FindStringSubmatch(page)
	if m == nil {
		t.Fatalf("sent nowhere: %s", words(page))
	}
	u, err := url.Parse(html.UnescapeString(m[1]))
	if err != nil || !strings.HasPrefix(u.String(), appBack+"?") || u.Query().Get("state") != "st&te" || u.Query().Get("iss") != "https://"+siteName {
		t.Fatalf("%s %v", m[1], err)
	}
	return u.Query()
}

func (a *webApp) exchange(code string) (int, map[string]any) {
	a.r.t.Helper()
	return a.form("grant_type", "authorization_code", "code", code, "client_id", a.id, "redirect_uri", appBack, "code_verifier", a.verifier, "resource", a.base+"/api/mcp")
}

func TestAnAppSignsInWithAPasskeyAndOneAddress(t *testing.T) {
	r, f, ada, key, _ := openSite(t)
	app := &webApp{person: f.visitor("203.0.113.88")}
	if code, _, _ := app.call("GET", app.base+"/.well-known/oauth-authorization-server", ""); code != 403 {
		t.Fatalf("it answers before agents may come in: %d", code)
	}
	if err := call(r.data, "POST", "/site", map[string]any{"address": "https://" + siteName, "open": true, "agents": true}, nil); err != nil {
		t.Fatal(err)
	}
	app.finds()

	// Whoever is not signed in learns nothing and gives nothing.
	if code, x := ada.taps(key); code != 200 {
		t.Fatal(code, x)
	}
	ada.agentLink("Duet")
	stranger := f.visitor("203.0.113.89")
	if s := stranger.get(app.asks()); !strings.Contains(s, `data-pass="in"`) || strings.Contains(s, `name="account"`) || strings.Contains(s, "<b>&lt;") || strings.Contains(s, "Duet <b>") {
		t.Fatal(s)
	}
	if _, s := stranger.post(app.asks(), url.Values{"do": {"new"}, "name": {"x"}, "task_usd": {"1"}, "day_usd": {"1"}, "days": {"0"}}); goOn.MatchString(s) {
		t.Fatal("a stranger let it in")
	}

	// What is not asked properly is not sent anywhere.
	for _, bad := range [][]string{{"redirect_uri", "https://evil.example/x"}, {"code_challenge_method", "plain"}, {"code_challenge", ""}, {"response_type", "token"}, {"client_id", "zc_e30"}, {"client_id", "x"}, {"resource", "https://other.example/mcp"}} {
		if code, s := ada.page(app.asks(bad...)); code != 400 || goOn.MatchString(s) {
			t.Errorf("%v: %d %s", bad, code, words(s))
		}
	}
	for _, back := range []string{"http://app.example.com/x", "javascript:alert(1)", "https://a@b.example/x", "myapp://x", "https://a.example/#x"} {
		if code, _, _ := app.call("POST", app.base+"/api/v1/oauth/register", `{"redirect_uris":["`+back+`"]}`); code != 400 {
			t.Errorf("%s: %d", back, code)
		}
	}

	// She sees who asks, and says no, then yes for one account.
	page := ada.get(app.asks())
	if s := words(page); !strings.Contains(s, "app.example.com") || !strings.Contains(s, "agents/duet-") {
		t.Fatal(s)
	}
	account := regexp.MustCompile(`name="account" value="([^"]+)"`).FindStringSubmatch(page)[1]
	if q := sentBack(t, ada.must(app.asks(), "do", "no")); q.Get("error") != "access_denied" || q.Get("code") != "" {
		t.Fatal(q)
	}
	yes := func() string {
		t.Helper()
		return sentBack(t, ada.must(app.asks(), "do", "yes", "account", account)).Get("code")
	}
	if code, s := ada.post(app.asks(), url.Values{"do": {"yes"}, "account": {"another"}}); code != 409 || goOn.MatchString(s) {
		t.Fatalf("an account that is not hers: %d", code)
	}

	// The code works once, for the app that asked.
	c := yes()
	if code, x := app.form("grant_type", "authorization_code", "code", c, "client_id", app.id, "redirect_uri", appBack, "code_verifier", strings.Repeat("w", 50)); code != 400 || x["error"] != "invalid_grant" {
		t.Fatalf("%d %v", code, x)
	}
	if code, _ := app.exchange(c); code != 400 {
		t.Fatal("a code can be tried twice")
	}
	c = yes()
	code, x := app.exchange(c)
	access, _ := x["access_token"].(string)
	refresh, _ := x["refresh_token"].(string)
	if code != 200 || x["token_type"] != "Bearer" || app.tools(access) != 200 {
		t.Fatalf("%d %v", code, x["error"])
	}
	if code, _, x := app.call("GET", app.base+"/api/v1/me", "", "Authorization", "Bearer "+access); code != 403 {
		t.Fatalf("it opens more than it was given for: %d %v", code, x)
	}
	if app.tools(refresh) != 401 {
		t.Fatal("a refresh token opens the tools")
	}
	if b, _ := os.ReadFile(filepath.Join(r.data, "api-keys.json")); strings.Contains(string(b), access) || strings.Contains(string(b), refresh) || !strings.Contains(string(b), "sign_ins") {
		t.Fatal("tokens are kept as they are")
	}

	// It outlives a crash, and gets new tokens by itself. An answer may get lost.
	kill9(r.daemon)
	r.daemonArgs = []string{"--web", webAddr}
	r.startDaemon()
	r.waitUp()
	r.until(20*time.Second, "the site is back", func() bool { code, _, _ := app.call("GET", app.base+"/healthz", ""); return code == 200 })
	if app.tools(access) != 200 {
		t.Fatal("signed out by a crash")
	}
	renew := func(token string) (int, map[string]any) {
		return app.form("grant_type", "refresh_token", "refresh_token", token, "client_id", app.id)
	}
	if code, _ := app.form("grant_type", "refresh_token", "refresh_token", refresh, "client_id", "zc_other"); code != 400 {
		t.Fatal("another app used its refresh token")
	}
	code, x = renew(refresh)
	code2, y := renew(refresh)
	if code != 200 || code2 != 200 || app.tools(x["access_token"].(string)) != 200 || app.tools(y["access_token"].(string)) != 200 {
		t.Fatalf("%d %d", code, code2)
	}

	// She sees it and signs it out; the account and its limits stay.
	people := ada.get("/people")
	sid := regexp.MustCompile(`name="app" value="([0-9a-f]+)"`).FindStringSubmatch(people)
	if sid == nil || !strings.Contains(words(people), "at app.example.com signed in") {
		t.Fatal(words(people))
	}
	ada.must("/agents/"+account+"/signout", "app", sid[1])
	if code, _ := renew(x["refresh_token"].(string)); code != 400 || app.tools(x["access_token"].(string)) != 401 {
		t.Fatal("still in")
	}

	// A code that is used by two ends what the first one got.
	c = yes()
	_, x = app.exchange(c)
	if code, _ := app.exchange(c); code != 400 || app.tools(x["access_token"].(string)) != 401 {
		t.Fatal("a stolen code left the sign-in alive")
	}

	// A new account, made on the way, and removed again.
	q := sentBack(t, ada.must(app.asks(), "do", "new", "name", "Second", "files", "1", "task_usd", "2", "day_usd", "3", "days", "7"))
	_, x = app.exchange(q.Get("code"))
	access = x["access_token"].(string)
	if app.tools(access) != 200 {
		t.Fatal("the new account does not work")
	}
	ada.must("/agents/" + r.agentID(ada, "Second") + "/remove")
	if app.tools(access) != 401 {
		t.Fatal("removed and still in")
	}
	if s := words(ada.get("/")); s == "" {
		t.Fatal("she was signed out")
	}
}
