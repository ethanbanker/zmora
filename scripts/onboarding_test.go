package scripts

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Duet's checker holds the onboarding page to its rules as it ships, and still finds
// what breaks one: a copy with a planted fault fails, naming it.
func TestOnboardingKeepsDuetsRules(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("no python3")
	}
	check := func(root string) (string, error) {
		out, err := exec.Command(py, "-I", filepath.Join(root, "dev", "onboarding", "check.py")).CombinedOutput()
		return string(out), err
	}
	if out, err := check(".."); err != nil || !strings.HasPrefix(out, "OK: 4 production files") {
		t.Fatalf("%v: %s", err, out)
	}
	tmp := t.TempDir()
	for _, f := range []string{"dev/onboarding/check.py", "dev/onboarding/mock.js", "dev/onboarding/preview-theme.css", "docs/ONBOARDING.md",
		"internal/daemon/web/ui/onboarding/index.html", "internal/daemon/web/ui/onboarding/onboarding.css",
		"internal/daemon/web/ui/onboarding/onboarding.js", "internal/daemon/web/ui/onboarding/api.js"} {
		b, err := os.ReadFile(filepath.Join("..", f))
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasSuffix(f, "onboarding.js") {
			b = append(b, "\nlocalStorage.setItem('k', 'v')\n"...)
		}
		os.MkdirAll(filepath.Join(tmp, filepath.Dir(f)), 0o755)
		os.WriteFile(filepath.Join(tmp, f), b, 0o644)
	}
	if out, err := check(tmp); err == nil || !strings.Contains(out, "onboarding.js: localStorage") {
		t.Fatalf("a planted fault was not found: %v: %s", err, out)
	}
}
