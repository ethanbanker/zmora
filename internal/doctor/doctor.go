// Package doctor looks at a machine for what Zmora needs and says how to fix what
// is missing. What it knows of the machine it reads below Root, so that a test can
// give it a made-up one.
package doctor

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"syscall"

	"zmora/internal/name"
)

// Result is one check.
type Result struct {
	Name   string
	OK     bool
	Blocks bool   // a problem that stops it working, or that leaves secrets open
	Found  string // what was seen
	Fix    string // what to do, when it is not OK
}

// Machine is what the checks look at.
type Machine struct {
	Root string // "/" or a made-up one
	User string
	Exe  string // this program, for AppArmor
}

// Here is this machine, as seen by the program that runs.
func Here() Machine {
	m := Machine{Root: "/"}
	if u, err := user.Current(); err == nil {
		m.User = u.Username
	}
	m.Exe, _ = os.Executable()
	return m
}

func (m Machine) read(p string) (string, bool) {
	b, err := os.ReadFile(filepath.Join(m.Root, p))
	return strings.TrimSpace(string(b)), err == nil
}

func ok(name, found string) Result { return Result{Name: name, OK: true, Found: found} }

func blocks(name, found, fix string) Result {
	return Result{Name: name, Blocks: true, Found: found, Fix: fix}
}

// The sandbox needs mount_setattr (5.12), openat2 (5.6) and an overlay with
// userxattr inside a user namespace (5.11).
const kernelMajor, kernelMinor = 5, 12

func Kernel(m Machine) Result {
	const what = "Linux kernel"
	release, found := m.read("proc/sys/kernel/osrelease")
	var major, minor int
	if _, err := fmt.Sscanf(release, "%d.%d", &major, &minor); !found || err != nil {
		return blocks(what, "its version cannot be read", "Run "+name.App+" on Linux 5.12 or newer.")
	}
	if major < kernelMajor || major == kernelMajor && minor < kernelMinor {
		return blocks(what, release+" is too old for the sandbox, which needs 5.12 or newer (mount_setattr; openat2; overlay with userxattr)",
			"Update to the newest kernel your Linux offers, at least 5.12, and restart the machine.")
	}
	return ok(what, release+", new enough for the sandbox")
}

// sysctl is how to change a setting now and after a restart.
func sysctl(key, value string) string {
	return fmt.Sprintf("sudo sysctl -w %s=%s\necho %s=%s | sudo tee /etc/sysctl.d/90-%s.conf", key, value, key, value, name.Command)
}

// Namespaces checks what lets a user without root make the sandbox's namespaces.
func Namespaces(m Machine) []Result {
	const what = "User namespaces"
	var out []Result
	switch n, found := m.read("proc/sys/user/max_user_namespaces"); {
	case !found:
		out = append(out, blocks(what, "this kernel has none", "Use a kernel built with user namespaces (CONFIG_USER_NS); the usual kernels of Linux distributions have them."))
	case n == "0":
		out = append(out, blocks(what, "turned off (user.max_user_namespaces is 0)", sysctl("user.max_user_namespaces", "10000")))
	default:
		out = append(out, ok(what, "up to "+n))
	}
	if v, found := m.read("proc/sys/kernel/unprivileged_userns_clone"); found {
		if v == "0" {
			out = append(out, blocks("User namespaces without root", "not allowed (kernel.unprivileged_userns_clone is 0)", sysctl("kernel.unprivileged_userns_clone", "1")))
		} else {
			out = append(out, ok("User namespaces without root", "allowed"))
		}
	}
	if v, found := m.read("proc/sys/kernel/apparmor_restrict_unprivileged_userns"); found {
		out = append(out, appArmor(m, v == "1"))
	}
	return out
}

func appArmor(m Machine, restricted bool) Result {
	const what = "AppArmor"
	if on, found := m.read("sys/module/apparmor/parameters/enabled"); !restricted || found && on != "Y" {
		return ok(what, "does not limit user namespaces")
	}
	if p := profile(m); p != "" {
		return ok(what, "limits user namespaces; the profile in "+p+" allows them to "+m.Exe)
	}
	file := "/etc/apparmor.d/" + name.Command
	lines := []string{"abi <abi/4.0>,", "include <tunables/global>", "profile " + name.Command + " " + m.Exe + " flags=(unconfined) {", "  userns,", "}"}
	for i, l := range lines {
		lines[i] = "'" + strings.ReplaceAll(l, "'", `'\''`) + "'"
	}
	return blocks(what, "limits user namespaces (kernel.apparmor_restrict_unprivileged_userns is 1), and no profile allows them to "+m.Exe,
		"Give this program a profile that allows them. If the program moves, do it again:\n"+
			"printf '%s\\n' "+strings.Join(lines, " ")+" | sudo tee "+file+"\n"+
			"sudo apparmor_parser -r "+file)
}

// profile finds an AppArmor profile that names this program and allows user namespaces.
func profile(m Machine) string {
	dir := filepath.Join(m.Root, "etc/apparmor.d")
	es, _ := os.ReadDir(dir)
	for _, x := range es {
		if !x.Type().IsRegular() {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, x.Name()))
		if s := string(b); err == nil && strings.Contains(s, m.Exe) && strings.Contains(s, "userns") {
			return "/etc/apparmor.d/" + x.Name()
		}
	}
	return ""
}

// Explain says what of the machine keeps the sandbox from working, with the fixes,
// or nothing if none of that was found.
func Explain(m Machine) string {
	var b strings.Builder
	for _, r := range append([]Result{Kernel(m)}, Namespaces(m)...) {
		if !r.OK {
			fmt.Fprintf(&b, "\n%s: %s.\nTo fix it:\n%s\n", r.Name, r.Found, indent(r.Fix))
		}
	}
	return b.String()
}

func indent(s string) string { return "    " + strings.ReplaceAll(s, "\n", "\n    ") }

// Linger: without it, a user's services end when they log out.
func Linger(m Machine) Result {
	const what = "Running after you log out"
	if _, err := os.Stat(filepath.Join(m.Root, "run/systemd/system")); err != nil {
		return Result{Name: what, Found: "this machine does not use systemd, so " + name.Command + " service does not work here",
			Fix: "Start " + name.Command + " up some other way when the machine starts, such as from cron with @reboot."}
	}
	if _, err := os.Stat(filepath.Join(m.Root, "var/lib/systemd/linger", m.User)); err == nil {
		return ok(what, "the service keeps running")
	}
	return Result{Name: what, Found: "the service stops when you log out of this machine", Fix: "loginctl enable-linger " + m.User}
}

// secrets are the files that let somebody sign in or use a provider.
var secrets = []string{"keys.json", "web-token", "config.json", "accounts.json", "hand/token"}

// DataFolder checks that only this user can open the data folder and its secrets.
func DataFolder(data string, uid int) Result {
	const what = "Data folder"
	fi, err := os.Stat(data)
	if errors.Is(err, fs.ErrNotExist) {
		return ok(what, data+" is not made yet; the first start makes it")
	} else if err != nil {
		return blocks(what, err.Error(), "Make sure "+data+" can be read by this user.")
	}
	var found, fix []string
	look := func(p string, fi fs.FileInfo, mode string) {
		if st, isUnix := fi.Sys().(*syscall.Stat_t); isUnix && int(st.Uid) != uid {
			found, fix = append(found, p+" belongs to another user"), append(fix, fmt.Sprintf("sudo chown %d %s", uid, p))
		}
		if fi.Mode().Perm()&0o077 != 0 {
			found, fix = append(found, fmt.Sprintf("others can open %s (%04o)", p, fi.Mode().Perm())), append(fix, "chmod "+mode+" "+p)
		}
	}
	look(data, fi, "700")
	for _, f := range secrets {
		p := filepath.Join(data, f)
		if fi, err := os.Lstat(p); err == nil {
			look(p, fi, "600")
		}
	}
	if len(found) > 0 {
		return blocks(what, strings.Join(found, "; "), strings.Join(fix, "\n"))
	}
	return ok(what, data+": only you can open it and its secret files")
}

const (
	gib = 1 << 30
	mib = 1 << 20
)

// Disk checks the room left where the data is. A backup takes up to twice the
// log for a moment.
func Disk(at string, free, logBytes uint64) Result {
	const what = "Free disk space"
	found := fmt.Sprintf("%d MB free at %s", free/mib, at)
	switch {
	case free < 100*mib:
		return blocks(what, found+"; the log cannot be written much longer", "Make room on that disk.")
	case free < max(gib, 3*logBytes):
		return Result{Name: what, Found: found + fmt.Sprintf("; it should be at least %d MB, so that backups fit", max(gib, 3*logBytes)/mib), Fix: "Make room on that disk."}
	}
	return ok(what, found)
}

// Claude is the Claude Code program. Only Claude subscriptions need it.
func Claude(path string, err error, needed bool) Result {
	const what = "Claude Code program"
	switch {
	case err == nil:
		return ok(what, "found at "+path)
	case !needed:
		return ok(what, "not found; it is only needed to use a Claude subscription")
	}
	return blocks(what, "not found, and a Claude subscription is set up to use it",
		"Install Claude Code and sign in to it, or set \"claude_bin\" in config.json to where it is.")
}

// Port checks one address that is configured. Zmora itself may hold it.
func Port(what, addr, flag string, taken error, ours bool) Result {
	switch {
	case taken == nil:
		return ok(what, addr+" is free")
	case ours:
		return ok(what, addr+" is used by "+name.App+" itself, which is running")
	case !errors.Is(taken, syscall.EADDRINUSE):
		return blocks(what, addr+" cannot be used: "+taken.Error(), "Give "+name.App+" an address of this machine with --"+flag+" ADDRESS:PORT.")
	}
	return blocks(what, addr+" is used by another program", "Stop what uses it, or give "+name.App+" another with --"+flag+" ADDRESS:PORT.")
}
