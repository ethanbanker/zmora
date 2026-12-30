package scripts

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The scratch gate and the fresh walk are release and restore tools, so
// their refusals and their happy path are tested like code. A stub
// binary stands in for zmora: what is tested is the script's own logic
// (scratch folder, argument order, never touching the source), while
// the real restore/rebuild proof is keep_test and backup_test.
func stubZmora(t *testing.T, log string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "zmora")
	script := "#!/bin/sh\necho \"$@\" >> " + log + "\n" +
		"case \"$1\" in version) echo 'zmora v0.0.0-test';; restore) echo '3 tasks are back';; rebuild) echo 'rebuilt 3 tasks, views identical';; esac\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

func TestScratchGateRestoreAndReplay(t *testing.T) {
	log := filepath.Join(t.TempDir(), "calls")
	bin := stubZmora(t, log)
	backup := filepath.Join(t.TempDir(), "backup.tgz")
	os.WriteFile(backup, []byte("not really a backup; the stub does not read it"), 0o600)

	out, err := exec.Command("bash", "scratch-gate.sh", "restore", backup, bin).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "PASS") {
		t.Fatalf("restore gate: %v\n%s", err, out)
	}
	calls, _ := os.ReadFile(log)
	if !strings.Contains(string(calls), "restore "+backup+" --data ") ||
		!strings.Contains(string(calls), "rebuild --data ") {
		t.Fatalf("gate calls:\n%s", calls)
	}
	if b, _ := os.ReadFile(backup); !strings.Contains(string(b), "not really") {
		t.Fatal("the source backup was touched")
	}

	// Replay of a data folder copies the log and rebuilds it; restore
	// refuses a folder, and a missing source is refused before anything.
	data := t.TempDir()
	os.WriteFile(filepath.Join(data, "zmora.db"), []byte("db"), 0o600)
	out, err = exec.Command("bash", "scratch-gate.sh", "replay", data, bin).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "PASS") || !strings.Contains(string(out), "not booting") {
		t.Fatalf("replay gate: %v\n%s", err, out)
	}
	for _, args := range [][]string{
		{"restore", data, bin},
		{"restore", filepath.Join(data, "nope.tgz"), bin},
		{"sideways", backup, bin},
		{"restore", backup, filepath.Join(data, "no-binary")},
	} {
		if out, err := exec.Command("bash", append([]string{"scratch-gate.sh"}, args...)...).CombinedOutput(); err == nil {
			t.Errorf("gate %v succeeded:\n%s", args, out)
		}
	}
}

func TestWalkAndGateScriptsParse(t *testing.T) {
	for _, f := range []string{"scratch-gate.sh", "fresh-walk.sh"} {
		if out, err := exec.Command("bash", "-n", f).CombinedOutput(); err != nil {
			t.Errorf("%s does not parse: %v\n%s", f, err, out)
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		// Both must label what a script cannot prove, in the script a
		// person runs, not only in a report.
		if f == "fresh-walk.sh" && !strings.Contains(string(b), "still owed by a person") {
			t.Error("fresh-walk does not label the human proof still owed")
		}
	}
	if out, err := exec.Command("bash", "fresh-walk.sh", "/nonexistent/zmora").CombinedOutput(); err == nil ||
		!strings.Contains(string(out), "no zmora binary") {
		t.Errorf("fresh-walk with no binary: %v\n%s", err, out)
	}
}
