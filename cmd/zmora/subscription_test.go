package main

import (
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"zmora/internal/model"
)

// A stand-in for Claude Code: it signs in as a terminal program does, with a link
// and a pasted code, then answers who is signed in and does the work.
const subStandIn = `#!/bin/sh
d=$CLAUDE_CONFIG_DIR
if [ "$1 $2" = "auth status" ]; then
  [ -e "$d/who" ] || { echo '{"loggedIn":false}'; exit 1; }
  echo "{\"loggedIn\":true,\"authMethod\":\"claude.ai\",\"apiProvider\":\"firstParty\",\"email\":\"$(cat $d/who)\"}"; exit
fi
if [ "$1 $2" = "auth login" ]; then
  [ -t 0 ] || { echo "not a terminal"; exit 2; }
  printf 'Visit:\r\n\033]8;;https://claude.ai/oauth/authorize?code=true&state=s1\007https://claude.ai/oauth/a\033]8;;\007\r\nPaste code here if prompted > '
  read code
  case "$code" in good-*#s1) n=${code#good-}; echo "${n%#s1}@x" > "$d/who"; echo "Login successful."; exit 0;; esac
  echo "OAuth error: Invalid code"; exit 1
fi
cat >/dev/null
case "$*" in *--model*) ;; *) exit ;; esac
echo '{"type":"result","subtype":"success","total_cost_usd":0,"usage":{"output_tokens":2},"result":"OK"}'
`

func TestAFreshSetupSignsInToASubscription(t *testing.T) {
	r := newRig(t)
	dir, home := t.TempDir(), t.TempDir()
	os.WriteFile(dir+"/claude", []byte(subStandIn), 0o755)
	b, _ := json.Marshal(model.Config{Claude: dir + "/claude"})
	os.WriteFile(dir+"/config.json", b, 0o600)
	// A sign-in left by Claude Code on this machine before Zmora came.
	os.MkdirAll(home+"/.claude", 0o700)
	os.WriteFile(home+"/.claude/who", []byte("old@x"), 0o600)
	r.daemon = r.spawn([]string{"HOME=" + home, "ANTHROPIC_API_KEY="}, "daemon", "--data", r.data, "--hand", "http://"+r.ad, "--hand-token-file", r.hdir+"/token", "--web", webAddr, "--config", dir+"/config.json")
	r.waitUp()
	r.cliOK("start", "on")
	jar, _ := cookiejar.New(nil)
	p := &person{r, r.webBase(), &http.Client{Jar: jar, Timeout: 30 * time.Second}}
	if code, _ := p.call("POST", "/setup/providers/signin", map[string]any{}); code != 401 {
		t.Fatalf("a sign-in before there is an owner: %d", code)
	}
	claim := p.callOK("POST", "/setup/owner/claim", map[string]string{"code": setupCode.FindString(r.cliOK("code")), "name": "Mara"})
	p.callOK("POST", "/setup/owner/passkey", map[string]any{"claim_token": claim["claim_token"], "credential": nil})

	// It is offered as a sign-in, and the key for the same models only as the advanced way.
	cat := p.callOK("GET", "/setup/providers/catalog", nil)
	si, _ := cat["signin"].(map[string]any)
	if si == nil || si["available"] != true || si["kind"] != "claude-code" {
		t.Fatalf("no sign-in offered: %v", cat["signin"])
	}
	for _, k := range cat["kinds"].([]any) {
		k := k.(map[string]any)
		if (k["id"] == "anthropic") != (k["advanced"] == true) {
			t.Errorf("%v: advanced %v", k["id"], k["advanced"])
		}
	}
	found, _ := si["found"].([]any)
	if len(found) != 1 || found[0].(map[string]any)["account"] != "old@x" {
		t.Fatalf("the sign-in on this machine: %v", si["found"])
	}

	signIn := func(name string) map[string]any {
		s := p.callOK("POST", "/setup/providers/signin", map[string]any{})
		if !strings.HasPrefix(s["url"].(string), "https://claude.ai/oauth/authorize?") || !strings.HasSuffix(s["url"].(string), "state=s1") {
			t.Fatalf("link: %v", s)
		}
		return p.callOK("POST", "/setup/providers/signin/"+s["id"].(string), map[string]string{"code": "good-" + name + "#s1"})
	}
	// A wrong code says why, and that sign-in is over.
	s := p.callOK("POST", "/setup/providers/signin", map[string]any{})
	if x := p.callOK("POST", "/setup/providers/signin/"+s["id"].(string), map[string]string{"code": "nope"}); x["ok"] != false || !strings.Contains(x["error"].(string), "Invalid code") {
		t.Fatalf("a wrong code: %v", x)
	}
	if x := p.callOK("POST", "/setup/providers/signin/"+s["id"].(string), map[string]string{"code": "good-a#s1"}); x["ok"] != false {
		t.Fatalf("a sign-in was used twice: %v", x)
	}
	// Two accounts, each tested and with its models.
	one, two := signIn("ada"), signIn("bo")
	for _, x := range []map[string]any{one, two} {
		if x["ok"] != true || len(x["models"].([]any)) == 0 || x["models"].([]any)[0].(map[string]any)["plan"] != true {
			t.Fatalf("signed in: %v", x)
		}
	}
	if again := signIn("ada"); again["id"] != one["id"] {
		t.Fatalf("one account signed in twice became two: %v %v", one["id"], again["id"])
	}
	used := p.callOK("POST", "/setup/providers/adopt", map[string]string{"dir": found[0].(map[string]any)["dir"].(string)})
	if used["ok"] != true || used["account"] != "old@x" {
		t.Fatalf("using the one on this machine: %v", used)
	}
	cfg := readCfg(t, dir)
	var subs []string
	for _, pr := range cfg.Providers {
		if pr.Kind == "claude-code" {
			subs = append(subs, pr.Account)
			if fi, err := os.Stat(pr.LoginDir); err != nil || fi.Mode().Perm()&0o077 != 0 {
				t.Errorf("%s: its folder %v %v", pr.Account, fi, err)
			}
		}
		if pr.Kind == "anthropic" {
			t.Errorf("a key provider was added: %+v", pr)
		}
	}
	if strings.Join(subs, " ") != "ada@x bo@x old@x" {
		t.Fatalf("subscriptions: %v", subs)
	}
	if left, _ := filepath.Glob(home + "/.claude-*"); len(left) != 2 {
		t.Fatalf("sign-in folders: %v", left) // the wrong one and the repeat are gone
	}
	main := one["models"].([]any)[0].(map[string]any)["id"].(string)
	p.callOK("PUT", "/setup/models", map[string]any{"main": main})
	// The accounts take turns: one chain step for each, with the same model.
	var steps []string
	for _, st := range readCfg(t, dir).Chains["mara"]["worker"].Steps {
		steps = append(steps, st.Provider+" "+st.Model)
	}
	slices.Sort(steps)
	if strings.Join(steps, ", ") != "claude-ada-x "+main+", claude-bo-x "+main+", claude-old-x "+main {
		t.Fatalf("chain: %v", steps)
	}
	if x := p.callOK("GET", "/setup/providers/catalog", nil)["signin"].(map[string]any); len(x["found"].([]any)) != 0 {
		t.Fatalf("one added is still offered: %v", x)
	}
}

// Under Providers the same sign-in is a page with a link and a box for the code.
func TestProvidersSignsInToAnotherAccount(t *testing.T) {
	r := newRig(t)
	dir, home := t.TempDir(), t.TempDir()
	os.WriteFile(dir+"/claude", []byte(subStandIn), 0o755)
	b, _ := json.Marshal(model.Config{Claude: dir + "/claude", People: []model.Person{{Name: "ada", Owner: true}}})
	os.WriteFile(dir+"/config.json", b, 0o600)
	r.daemon = r.spawn([]string{"HOME=" + home}, "daemon", "--data", r.data, "--hand", "http://"+r.ad, "--hand-token-file", r.hdir+"/token", "--web", webAddr, "--config", dir+"/config.json")
	r.waitUp()
	p := r.signInWith("ada")
	page := words(p.get("/providers/new?kind=claude-code"))
	if !strings.Contains(page, "No key is needed") || !strings.Contains(page, "Advanced: a sign-in folder") {
		t.Fatalf("the page: %s", page)
	}
	code, pg := p.post("/providers/signin", url.Values{})
	if code != 200 || !strings.Contains(pg, `href="https://claude.ai/oauth/authorize?code=true&amp;state=s1"`) {
		t.Fatalf("%d %s", code, words(pg))
	}
	m := regexp.MustCompile(`action="/providers/signin/([0-9a-f]+)/code"`).FindStringSubmatch(pg)
	if m == nil {
		t.Fatal(words(pg))
	}
	id := m[1]
	code, pg = p.post("/providers/signin/"+id+"/code", url.Values{"code": {"good-cy#s1"}})
	if code != 200 || !strings.Contains(words(pg), "cy@x") {
		t.Fatalf("%d %s", code, words(pg))
	}
	if cfg := readCfg(t, dir); len(cfg.Providers) != 1 || cfg.Providers[0].Account != "cy@x" || cfg.Providers[0].Owner != "ada" {
		t.Fatalf("%+v", cfg.Providers)
	}
}

func readCfg(t *testing.T, dir string) model.Config {
	t.Helper()
	var c model.Config
	b, err := os.ReadFile(dir + "/config.json")
	if err == nil {
		err = json.Unmarshal(b, &c)
	}
	if err != nil {
		t.Fatal(err)
	}
	return c
}
