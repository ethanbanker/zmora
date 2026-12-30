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
	for _, name := range []string{"../deploy/install.sh", "../deploy/proxmox-install.sh", "../deploy/zmora-ctl", "release.sh", "cut.sh", "publish-github.sh", "verify-release.sh", "release-key.sh"} {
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
	for _, f := range []string{"../deploy/install.sh", "../deploy/proxmox-install.sh", "../deploy/zmora-ctl"} {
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

// zmora-ctl is on the PATH of an ordinary shell: install.sh links it from /usr/local/bin
// (on every install and update), and run there without root it says what to do instead
// of "command not found".
func TestZmoraCtlIsOnThePath(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("runs as root")
	}
	tpl, err := os.ReadFile("../deploy/install.sh")
	if err != nil {
		t.Fatal(err)
	}
	link := "ln -sfn /usr/local/sbin/zmora-ctl /usr/local/bin/zmora-ctl"
	at, first := strings.Index(string(tpl), link), strings.Index(string(tpl), "/usr/local/sbin/zmora-ctl newest")
	if at < 0 || first < 0 || at > first {
		t.Fatalf("install.sh does not link zmora-ctl into /usr/local/bin before it is used (%d, %d)", at, first)
	}
	dir := t.TempDir()
	for _, d := range []string{"sbin", "bin"} {
		os.Mkdir(filepath.Join(dir, d), 0o755)
	}
	ctl, _ := os.ReadFile("../deploy/zmora-ctl")
	os.WriteFile(filepath.Join(dir, "sbin", "zmora-ctl"), ctl, 0o755)
	os.Symlink(filepath.Join(dir, "sbin", "zmora-ctl"), filepath.Join(dir, "bin", "zmora-ctl"))
	for _, tool := range []string{"bash", "env", "id", "readlink"} { // and no sudo
		if p, err := exec.LookPath(tool); err == nil {
			os.Symlink(p, filepath.Join(dir, "bin", tool))
		}
	}
	cmd := exec.Command("bash", "-c", "zmora-ctl update")
	cmd.Env = []string{"PATH=" + filepath.Join(dir, "bin")} // stdin is no terminal: never sudo
	cmd.Stdin = nil
	out, _ := cmd.CombinedOutput()
	if !strings.Contains(string(out), "run it as root: su -c 'zmora-ctl update'") {
		t.Errorf("%s", out)
	}
}

// An update on a site open to the internet: zmora code makes no code there (passkeys
// only), and the update must not be undone for that. When an update is undone, the
// version file goes back too, or zmora-ctl says "already on" the version it undid and
// never tries again.
func TestAnUpdateOfAPasskeySiteGoesThrough(t *testing.T) {
	b, err := os.ReadFile("../deploy/install.sh")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	if !strings.Contains(s, "for f in previous previous-backup version; do") {
		t.Error("an undone update leaves the new version in $LIB/version")
	}
	owner := s[strings.Index(s, `step "Owner"`):]
	owner = owner[:strings.Index(owner, "# ---- done")]
	die := strings.Index(owner, `die "no setup code came out`)
	pass := strings.Index(owner, `-n "${UPDATING:-}"`)
	if die < 0 || pass < 0 || pass > die {
		t.Errorf("the owner step stops an update for want of a code (%d, %d):\n%s", pass, die, owner)
	}
}

// Rolling back onto data the newer program wrote can leave the older
// program unable to answer; rollback must then put the running program
// back by itself, like a failed update undoes itself, and say so.
func TestRollbackUndoesItselfWhenTheOldProgramCannotAnswer(t *testing.T) {
	ctl, err := os.ReadFile("../deploy/zmora-ctl")
	if err != nil {
		t.Fatal(err)
	}
	s := string(ctl)
	i := strings.Index(s, "\nrollback)")
	if i < 0 {
		t.Fatal("zmora-ctl has no rollback")
	}
	rb := s[i:]
	for _, want := range []string{
		"the data stays as",     // warns before, not after
		"if ! answers 60; then", // checks, does not assume
		`ln -sfn "$now" "$BIN"`, // puts the running program back
		"going back did not work and was undone",
		"rollback --data", // names the way that also restores data
	} {
		if !strings.Contains(rb, want) {
			t.Errorf("rollback lacks %q", want)
		}
	}
	if strings.Contains(rb, `answers 60 || die "it does not answer after going back`) {
		t.Error("rollback still leaves a non-answering program in place")
	}
	// A start that itself fails must reach the answers check (and the
	// undo), not exit under set -e with the old program linked.
	if n := strings.Count(rb, "user_ctl start zmora.service || true"); n < 2 {
		t.Errorf("rollback start failures can exit before the undo: %d guarded starts", n)
	}
	if strings.Contains(rb, "\n  user_ctl start zmora.service\n") {
		t.Error("rollback has an unguarded start before its answers check")
	}
}
