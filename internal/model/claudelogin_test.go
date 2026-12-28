package model

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A stand-in for Claude Code's sign-in. Like it, it asks for the code only on a
// terminal, and prints the link as a terminal hyperlink cut short on screen.
const loginStandIn = `#!/bin/sh
d=$CLAUDE_CONFIG_DIR
if [ "$1 $2" = "auth status" ]; then
  if [ -e "$d/who" ]; then echo "{\"loggedIn\":true,\"authMethod\":\"claude.ai\",\"apiProvider\":\"firstParty\",\"email\":\"$(cat $d/who)\"}"; exit; fi
  echo '{"loggedIn":false}'; exit 1
fi
[ -t 0 ] || { echo "not a terminal"; exit 2; }
[ -n "$ANTHROPIC_API_KEY" ] && { echo "a key leaked in"; exit 3; }
printf 'Opening browser to sign in\r\nIf the browser did not open, visit:\r\n\033]8;;https://claude.ai/oauth/authorize?code=true&client_id=c&state=s1\007https://claude.ai/oauth/auth\033]8;;\007\r\nPaste code here if prompted > '
read code
if [ "$code" = "good#s1" ]; then echo ada@x > "$d/who"; echo "Login successful."; exit 0; fi
echo "OAuth error: Invalid code"; exit 1
`

func standInLogin(t *testing.T) (bin, dir string) {
	t.Helper()
	d := t.TempDir()
	bin = filepath.Join(d, "claude")
	if err := os.WriteFile(bin, []byte(loginStandIn), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ANTHROPIC_API_KEY", "sk-not-to-be-used")
	return bin, filepath.Join(d, "login")
}

func TestASignInTakesTheCodeFromThePage(t *testing.T) {
	bin, dir := standInLogin(t)
	l, err := StartLogin(bin, dir)
	if err != nil {
		t.Fatal(err)
	}
	if l.URL != "https://claude.ai/oauth/authorize?code=true&client_id=c&state=s1" {
		t.Fatalf("link %q", l.URL)
	}
	who, err := l.Finish(context.Background(), bin, "  good#s1 \n")
	if err != nil || who.Account != "ada@x" {
		t.Fatalf("%v %+v", err, who)
	}
	if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("sign-in folder: %v %v", fi, err)
	}
}

func TestAWrongCodeSaysWhy(t *testing.T) {
	bin, dir := standInLogin(t)
	l, err := StartLogin(bin, dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.Finish(context.Background(), bin, "bad"); err == nil || !strings.Contains(err.Error(), "Invalid code") {
		t.Fatalf("%v", err)
	}
	if _, err := l.Finish(context.Background(), bin, "x\x1b[2J"); err == nil {
		t.Fatal("a code with control characters was passed on")
	}
}

func TestASignInWithoutTheProgramSaysSo(t *testing.T) {
	_, err := StartLogin(filepath.Join(t.TempDir(), "nothing-here"), t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Fatalf("%v", err)
	}
}

func TestTheLinkIsFoundAsPrinted(t *testing.T) {
	out := "visit:\r\n\x1b[1mhttps://claude.ai/oauth/authorize?code=true&state=x\x1b[0m\r\nPaste code here if prompted > "
	if u := loginURL(out); u != "https://claude.ai/oauth/authorize?code=true&state=x" {
		t.Fatalf("%q", u)
	}
	if u := loginURL("see https://example.com/oauth/x"); u != "" {
		t.Fatalf("a link elsewhere was taken: %q", u)
	}
}

// With the real Claude Code (ZMORA_REAL_CLAUDE=1): its link is found, and a wrong
// code is refused with its reason. Nothing is signed in to.
func TestTheRealSignInShowsALinkAndRefusesAWrongCode(t *testing.T) {
	if os.Getenv("ZMORA_REAL_CLAUDE") == "" {
		t.Skip("set ZMORA_REAL_CLAUDE=1 to run it with the real Claude Code")
	}
	dir := filepath.Join(t.TempDir(), "login")
	l, err := StartLogin("", dir)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(l.URL, "https://claude.ai/oauth/authorize?") || len(l.URL) < 60 {
		t.Fatalf("link %.45q…", l.URL)
	}
	_, err = l.Finish(context.Background(), "", "not-a-real-code#nothing")
	t.Logf("a wrong code: %v", err)
	if err == nil {
		t.Fatal("a wrong code signed in")
	}
}
