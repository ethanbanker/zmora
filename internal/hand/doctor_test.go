package hand

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"zmora/internal/doctor"
)

// The doctor runs the same self-test as a hand at start.
func TestSelfTestOnItsOwn(t *testing.T) {
	if err := SelfTest(t.TempDir()); err != nil {
		// Same environment skip as the hand tests: AppArmor
		// forbidding user namespaces is not a code failure.
		if strings.Contains(err.Error(), "operation not permitted") {
			t.Skipf("sandbox unavailable here: %v", err)
		}
		t.Fatal(err)
	}
}

// When the sandbox fails at start, the hand says what the doctor would.
func TestASandboxThatFailsIsExplained(t *testing.T) {
	root := t.TempDir()
	for p, text := range map[string]string{"proc/sys/kernel/osrelease": "5.4.0-200-generic", "proc/sys/user/max_user_namespaces": "0"} {
		os.MkdirAll(filepath.Join(root, filepath.Dir(p)), 0o755)
		os.WriteFile(filepath.Join(root, p), []byte(text), 0o644)
	}
	m := doctor.Machine{Root: root, User: "ada", Exe: "/opt/zmora/zmora"}
	err := sandboxFailed(errors.New("mount: operation not permitted"), m)
	for _, want := range []string{"so this hand will not start: mount: operation not permitted", doctor.Explain(m),
		"Linux kernel: 5.4.0-200-generic is too old", "sudo sysctl -w user.max_user_namespaces=10000"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("no %q in:\n%v", want, err)
		}
	}
}
