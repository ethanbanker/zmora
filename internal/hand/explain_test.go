package hand

import (
	"strings"
	"testing"
)

// A sandbox that cannot start says why, and the command or file that fixes it.
func TestASandboxThatCannotStartSaysWhatToDo(t *testing.T) {
	ok := host{kernel: "6.8.0-31-generic", apparmor: "0", clone: "", maxNS: "15000"}
	with := func(edit func(*host)) host { h := ok; edit(&h); return h }
	for _, c := range []struct {
		name, raw string
		h         host
		want      []string
	}{
		{"ubuntu apparmor", "nothing was run: sandbox: private mounts: operation not permitted", with(func(h *host) { h.apparmor = "1" }),
			[]string{"AppArmor", "/etc/apparmor.d/zmora", "userns,", "sudo apparmor_parser -r /etc/apparmor.d/zmora", "private mounts: operation not permitted"}},
		{"debian switch", "nothing was run: fork/exec /proc/self/exe: operation not permitted", with(func(h *host) { h.clone = "0" }),
			[]string{"sudo sysctl -w kernel.unprivileged_userns_clone=1", "/etc/sysctl.d/60-zmora.conf"}},
		{"no namespaces", "nothing was run: fork/exec /proc/self/exe: no space left on device", with(func(h *host) { h.maxNS = "0" }),
			[]string{"sudo sysctl -w user.max_user_namespaces=15000"}},
		{"old kernel", "nothing was run: sandbox: read-only root: function not implemented", with(func(h *host) { h.kernel = "5.4.0-150-generic" }),
			[]string{"Linux 5.4.0-150-generic", "5.12 or newer"}},
		{"no overlay", "nothing was run: sandbox: overlay: invalid argument", ok, []string{"userxattr", "sudo modprobe overlay"}},
		{"missing call", "nothing was run: sandbox: pivot_root: function not implemented", ok, []string{"5.12 or newer"}},
		{"container", "nothing was run: fork/exec /proc/self/exe: operation not permitted", ok, []string{"container"}},
	} {
		got := explain(c.raw, c.h)
		for _, w := range c.want {
			if !strings.Contains(got, w) {
				t.Errorf("%s: no %q in:\n%s", c.name, w, got)
			}
		}
	}
	if got := explain("something else", ok); got != "something else" {
		t.Errorf("an error it knows nothing about changed: %q", got)
	}
	if !(host{kernel: "5.11.0"}).older(5, 12) || (host{kernel: "6.1.0"}).older(5, 12) || (host{kernel: "x"}).older(5, 12) {
		t.Error("kernel versions")
	}
}
