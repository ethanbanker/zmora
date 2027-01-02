package main

import (
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().String()
}

// doctor runs it and checks that it fails exactly when something blocks.
func doctorSays(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command(bin, append([]string{"doctor"}, args...)...).CombinedOutput()
	if blocked := strings.Contains(string(out), "\nBLOCKS ") || strings.HasPrefix(string(out), "BLOCKS "); blocked != (err != nil) {
		t.Fatalf("blocked %v, but it ended with %v:\n%s", blocked, err, out)
	}
	return string(out)
}

func TestDoctorWithoutData(t *testing.T) {
	parent := t.TempDir()
	data := filepath.Join(parent, "data")
	out := doctorSays(t, "--data", data, "--web", freeAddr(t), "--hand", freeAddr(t))
	// On a machine whose AppArmor forbids user namespaces the
	// self-test rightly blocks instead; that is the doctor working.
	if !strings.Contains(out, "ok       Sandbox self-test: commands run sealed off") &&
		!strings.Contains(out, "BLOCKS   Sandbox self-test: AppArmor does not let programs use user namespaces") {
		t.Errorf("no sandbox self-test verdict in:\n%s", out)
	}
	for _, want := range []string{"Data folder: " + data + " is not made yet",
		"Web page: 127.0.0.1:", "Command runner: 127.0.0.1:", "Claude Code program: ", "Linux kernel: "} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	if es, _ := os.ReadDir(parent); len(es) != 0 {
		t.Fatalf("it left %v", es)
	}
}

func TestDoctorBesideARunningDaemon(t *testing.T) {
	r := newRig(t)
	kill9(r.hand)
	r.hdir = r.data + "/hand" // as up has it, with its token
	r.startHand()
	r.daemonArgs = []string{"--web", webAddr}
	r.startDaemon()
	r.waitUp()
	web := strings.TrimPrefix(r.webBase(), "http://")
	out := doctorSays(t, "--data", r.data, "--web", web, "--hand", r.ad)
	for _, want := range []string{"ok       Web page: " + web + " is used by Zmora itself", "ok       Command runner: " + r.ad + " is used by Zmora itself",
		"ok       Data folder: " + r.data + ": only you can open it", "ok       Sandbox self-test"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}

	// A secret others can read, and a port of another program.
	os.Chmod(r.data+"/web-token", 0o644)
	other, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	out = doctorSays(t, "--data", r.data, "--web", other.Addr().String(), "--hand", r.ad)
	for _, want := range []string{"BLOCKS   Data folder: others can open " + r.data + "/web-token (0644)", "chmod 600 " + r.data + "/web-token",
		"BLOCKS   Web page: " + other.Addr().String() + " is used by another program", "--web ADDRESS:PORT", "zmora: 2 problems keep Zmora from working"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	if es, _ := filepath.Glob(r.data + "/.zmora-doctor-*"); len(es) != 0 {
		t.Fatalf("it left %v", es)
	}
}

// The usual moment for doctor is right after a new program was put in place, while
// the old one still runs.
func TestDoctorKnowsAnOlderHand(t *testing.T) {
	data := t.TempDir()
	os.MkdirAll(filepath.Join(data, "hand"), 0o700)
	os.WriteFile(filepath.Join(data, "hand", "token"), []byte("secret\n"), 0o600)
	for _, c := range []struct {
		ledger string
		status int
		want   bool
	}{{"l1", 200, true}, {"", 200, false}, {"l1", 401, false}} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Hand-Version", "1")
			w.Header().Set("X-Hand-Ledger", c.ledger)
			w.WriteHeader(c.status)
		}))
		if got := ourHand(data, strings.TrimPrefix(s.URL, "http://")); got != c.want {
			t.Errorf("%+v: %v", c, got)
		}
		s.Close()
	}
}
