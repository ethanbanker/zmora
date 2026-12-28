// Package scripts holds the tests of the shell scripts beside them.
package scripts

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// linked lists "path version" of every module in the release builds.
func linked(t *testing.T) []string {
	t.Helper()
	seen := map[string]bool{}
	var out []string
	for _, arch := range []string{"amd64", "arm64"} {
		c := exec.Command("go", "list", "-deps", "-f", "{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}}{{end}}{{end}}", "./cmd/zmora")
		c.Dir = ".."
		c.Env = append(os.Environ(), "GOOS=linux", "GOARCH="+arch, "CGO_ENABLED=0")
		b, err := c.Output()
		if err != nil {
			t.Fatalf("go list: %v", err)
		}
		for _, m := range strings.Split(strings.TrimSpace(string(b)), "\n") {
			if m != "" && !seen[m] {
				seen[m] = true
				out = append(out, m)
			}
		}
	}
	return out
}

func TestNoticesNameEveryLinkedModule(t *testing.T) {
	b, err := os.ReadFile("../THIRD_PARTY_NOTICES")
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	mods := linked(t)
	if len(mods) == 0 {
		t.Fatal("go list found no modules")
	}
	for _, m := range mods {
		if !strings.Contains(text, "\nModule: "+m+": ") {
			t.Errorf("%s is linked into the program and missing from THIRD_PARTY_NOTICES; run scripts/notices.sh", m)
		}
	}
	for _, part := range []string{"\nGo standard library ", "\nFonts: "} {
		if !strings.Contains(text, part) {
			t.Errorf("no section starting %q", strings.TrimSpace(part))
		}
	}
}

// The licence has to be the official text to the letter, and to go along with every
// build, together with the notice.
func TestTheLicenceGoesAlong(t *testing.T) {
	b, err := os.ReadFile("../LICENSE")
	if err != nil {
		t.Fatal(err)
	}
	// https://www.apache.org/licenses/LICENSE-2.0.txt
	if got := fmt.Sprintf("%x", sha256.Sum256(b)); got != "cfc7749b96f63bd31c3c42b5c471bf756814053e847c10f3eb003417bc523d30" {
		t.Errorf("LICENSE is not the Apache License 2.0 as published: %s", got)
	}
	script, err := os.ReadFile("release.sh")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"LICENSE", "NOTICE", "THIRD_PARTY_NOTICES"} {
		if _, err := os.Stat("../" + f); err != nil {
			t.Error(err)
		}
		if n := strings.Count(string(script), f); n < 3 { // removed, copied, summed
			t.Errorf("release.sh leaves %s out", f)
		}
	}
}
