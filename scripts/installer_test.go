package scripts

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The installer has to say why it stops, also before anything is installed: a script
// that ends without a word is the worst way to fail. Run as someone who is not root,
// it must get as far as the root check and say so.
func TestTheInstallerSaysWhyItStops(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("runs as root; the root check cannot be reached")
	}
	tpl, err := os.ReadFile("../deploy/install.sh")
	if err != nil {
		t.Fatal(err)
	}
	ctl, err := os.ReadFile("../deploy/zmora-ctl")
	if err != nil {
		t.Fatal(err)
	}
	helper, err := os.ReadFile("../deploy/zmora-host")
	if err != nil {
		t.Fatal(err)
	}
	s := string(tpl)
	for k, v := range map[string]string{"@HOST@": strings.TrimRight(string(helper), "\n"), "@REPO@": "owner/name", "@VERSION@": "v0.0.1", "@SHA256_AMD64@": strings.Repeat("0", 64),
		"@SHA256_ARM64@": strings.Repeat("1", 64), "@KEYS@": "0123456789abcdef:AAAA", "@CTL@": strings.TrimRight(string(ctl), "\n")} {
		if !strings.Contains(s, k) {
			t.Fatalf("install.sh has no %s", k)
		}
		s = strings.ReplaceAll(s, k, v)
	}
	f := filepath.Join(t.TempDir(), "install.sh")
	if err := os.WriteFile(f, []byte(s), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, env := range [][]string{nil, {"ZMORA_CHANNEL=dev", "ZMORA_PORT=8000"}} {
		cmd := exec.Command("bash", f)
		cmd.Env = append(os.Environ(), env...)
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Fatalf("install.sh as non-root succeeded: %s", out)
		}
		if !strings.Contains(string(out), "run it as root") {
			t.Errorf("install.sh %v stopped without saying why:\n%s", env, out)
		}
	}
	for _, name := range []string{"../deploy/install.sh", "../deploy/zmora-ctl", "release.sh", "cut.sh", "publish-github.sh", "verify-release.sh", "release-key.sh"} {
		if out, err := exec.Command("bash", "-n", name).CombinedOutput(); err != nil {
			t.Errorf("%s does not parse: %s", name, out)
		}
	}
}

// Publishing is the one step that leaves this machine, so it must refuse without the
// owner's yes, given with the tag.
func TestPublishingNeedsTheOwnersYes(t *testing.T) {
	for _, yes := range []string{"", "yes", "v0.0.2"} {
		cmd := exec.Command("bash", "publish-github.sh", "v0.0.1")
		cmd.Env = append(os.Environ(), "ZMORA_PUBLISH_YES="+yes)
		out, err := cmd.CombinedOutput()
		if err == nil || !strings.Contains(string(out), "needs the owner's yes") {
			t.Errorf("ZMORA_PUBLISH_YES=%q: %v\n%s", yes, err, out)
		}
	}
}

// Both scripts run under pipefail. "cmd | head" there kills cmd with SIGPIPE once its
// output passes a pipe buffer, and the script stops: zmora-ctl update did exactly that
// on the long notes of v0.1.0. sed -n '1,Np' reads to the end instead.
func TestTheDeployScriptsDoNotCutPipesShort(t *testing.T) {
	for _, f := range []string{"../deploy/install.sh", "../deploy/zmora-ctl"} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for i, l := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(strings.TrimSpace(l), "#") {
				continue
			}
			if strings.Contains(l, "| head") || strings.Contains(l, "|head") {
				t.Errorf("%s:%d stops reading a pipe early (SIGPIPE under pipefail): %s", f, i+1, strings.TrimSpace(l))
			}
		}
	}
}
