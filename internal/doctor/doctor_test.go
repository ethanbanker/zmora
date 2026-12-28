package doctor

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// machine is a made-up one with these files. A healthy one has a new kernel,
// user namespaces and systemd.
func machine(t *testing.T, files map[string]string) Machine {
	t.Helper()
	root := t.TempDir()
	all := map[string]string{"proc/sys/kernel/osrelease": "6.8.0-41-generic", "proc/sys/user/max_user_namespaces": "63000", "run/systemd/system/": ""}
	for k, v := range files {
		all[k] = v
	}
	for p, text := range all {
		if p = filepath.Join(root, p); strings.HasSuffix(p, "/") || text == "-" {
			if text != "-" {
				os.MkdirAll(p, 0o755)
			}
			continue
		}
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(text+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return Machine{Root: root, User: "ada", Exe: "/opt/zmora/zmora"}
}

func want(t *testing.T, r Result, okay, blocking bool, words ...string) {
	t.Helper()
	if r.OK != okay || r.Blocks != blocking {
		t.Errorf("%s: ok %v, blocks %v: %+v", r.Name, r.OK, r.Blocks, r)
	}
	for _, w := range words {
		if !strings.Contains(r.Found+"\n"+r.Fix, w) {
			t.Errorf("%s: no %q in %+v", r.Name, w, r)
		}
	}
}

func TestKernel(t *testing.T) {
	for release, good := range map[string]bool{"6.8.0-41-generic": true, "5.12.0": true, "5.15.0-100-generic": true, "5.11.22": false, "4.19.0-27-amd64": false, "": false} {
		r := Kernel(machine(t, map[string]string{"proc/sys/kernel/osrelease": release}))
		if good {
			want(t, r, true, false)
		} else {
			want(t, r, false, true, "5.12")
		}
	}
	want(t, Kernel(machine(t, map[string]string{"proc/sys/kernel/osrelease": "-"})), false, true, "cannot be read")
}

func TestNamespaces(t *testing.T) {
	one := func(files map[string]string, name string) Result {
		t.Helper()
		for _, r := range Namespaces(machine(t, files)) {
			if r.Name == name {
				return r
			}
		}
		t.Fatalf("no check %q", name)
		return Result{}
	}
	if rs := Namespaces(machine(t, nil)); len(rs) != 1 || !rs[0].OK {
		t.Fatalf("%+v", rs)
	}
	want(t, one(map[string]string{"proc/sys/user/max_user_namespaces": "0"}, "User namespaces"), false, true,
		"sudo sysctl -w user.max_user_namespaces=10000", "/etc/sysctl.d/90-zmora.conf")
	want(t, one(map[string]string{"proc/sys/user/max_user_namespaces": "-"}, "User namespaces"), false, true, "CONFIG_USER_NS")
	want(t, one(map[string]string{"proc/sys/kernel/unprivileged_userns_clone": "0"}, "User namespaces without root"), false, true,
		"sudo sysctl -w kernel.unprivileged_userns_clone=1")
	want(t, one(map[string]string{"proc/sys/kernel/unprivileged_userns_clone": "1"}, "User namespaces without root"), true, false)

	restricted := map[string]string{"proc/sys/kernel/apparmor_restrict_unprivileged_userns": "1", "sys/module/apparmor/parameters/enabled": "Y"}
	want(t, one(restricted, "AppArmor"), false, true, `'profile zmora /opt/zmora/zmora flags=(unconfined) {' '  userns,' '}' | sudo tee /etc/apparmor.d/zmora`,
		"sudo apparmor_parser -r /etc/apparmor.d/zmora")
	restricted["etc/apparmor.d/zmora"] = "profile zmora /opt/zmora/zmora flags=(unconfined) {\n  userns,\n}"
	want(t, one(restricted, "AppArmor"), true, false, "/etc/apparmor.d/zmora")
	restricted["etc/apparmor.d/zmora"] = "profile zmora /usr/bin/zmora flags=(unconfined) {\n  userns,\n}"
	want(t, one(restricted, "AppArmor"), false, true) // of a program somewhere else
	want(t, one(map[string]string{"proc/sys/kernel/apparmor_restrict_unprivileged_userns": "0"}, "AppArmor"), true, false)
	want(t, one(map[string]string{"proc/sys/kernel/apparmor_restrict_unprivileged_userns": "1", "sys/module/apparmor/parameters/enabled": "N"}, "AppArmor"), true, false)
}

// What the hand says when its sandbox fails is the same as what the doctor says.
func TestExplain(t *testing.T) {
	if s := Explain(machine(t, nil)); s != "" {
		t.Fatalf("a healthy machine: %q", s)
	}
	s := Explain(machine(t, map[string]string{"proc/sys/kernel/osrelease": "5.4.0", "proc/sys/kernel/apparmor_restrict_unprivileged_userns": "1"}))
	for _, w := range []string{"Linux kernel: 5.4.0 is too old", "AppArmor: limits user namespaces", "To fix it:\n    Give this program a profile", "\n    sudo apparmor_parser -r /etc/apparmor.d/zmora\n"} {
		if !strings.Contains(s, w) {
			t.Errorf("no %q in:\n%s", w, s)
		}
	}
}

func TestLinger(t *testing.T) {
	want(t, Linger(machine(t, nil)), false, false, "stops when you log out", "loginctl enable-linger ada")
	want(t, Linger(machine(t, map[string]string{"var/lib/systemd/linger/ada": ""})), true, false)
	want(t, Linger(machine(t, map[string]string{"run/systemd/system/": "-"})), false, false, "does not use systemd")
}

func TestDataFolder(t *testing.T) {
	uid := os.Getuid()
	data := filepath.Join(t.TempDir(), "data")
	want(t, DataFolder(data, uid), true, false, "not made yet")
	os.MkdirAll(filepath.Join(data, "hand"), 0o700)
	os.Chmod(data, 0o700)
	for _, f := range []string{"keys.json", "web-token", "config.json", "hand/token", "zmora.db"} {
		os.WriteFile(filepath.Join(data, f), []byte("x"), 0o600)
	}
	want(t, DataFolder(data, uid), true, false)
	os.Chmod(data, 0o755)
	os.Chmod(filepath.Join(data, "hand/token"), 0o644)
	want(t, DataFolder(data, uid), false, true, "chmod 700 "+data+"\n", "chmod 600 "+filepath.Join(data, "hand/token"))
	os.Chmod(data, 0o700)
	os.Chmod(filepath.Join(data, "hand/token"), 0o600)
	want(t, DataFolder(data, uid+1), false, true, "belongs to another user")
}

func TestDisk(t *testing.T) {
	want(t, Disk("/d", 50*mib, 0), false, true)
	want(t, Disk("/d", 500*mib, 0), false, false, "at least 1024 MB")
	want(t, Disk("/d", 2*gib, 0), true, false, "2048 MB free at /d")
	want(t, Disk("/d", 2*gib, gib), false, false, "at least 3072 MB")
}

func TestClaudeAndPorts(t *testing.T) {
	missing := errors.New("not found")
	want(t, Claude("/usr/bin/claude", nil, true), true, false, "/usr/bin/claude")
	want(t, Claude("", missing, false), true, false, "only needed to use a Claude subscription")
	want(t, Claude("", missing, true), false, true, "claude_bin")

	want(t, Port("Web page", "127.0.0.1:1", "web", nil, false), true, false, "free")
	want(t, Port("Web page", "127.0.0.1:1", "web", syscall.EADDRINUSE, true), true, false, "Zmora itself")
	want(t, Port("Web page", "127.0.0.1:1", "web", syscall.EADDRINUSE, false), false, true, "another program", "--web ADDRESS:PORT")
	want(t, Port("Web page", "192.0.2.1:1", "web", syscall.EADDRNOTAVAIL, false), false, true, "cannot be used")
}
