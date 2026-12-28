package hand

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// host is what decides whether the sandbox can start on a machine.
type host struct {
	kernel   string // such as 6.8.0-31-generic
	apparmor string // kernel.apparmor_restrict_unprivileged_userns; "" if there is none
	clone    string // kernel.unprivileged_userns_clone, of Debian kernels; "" if there is none
	maxNS    string // user.max_user_namespaces
}

func thisHost() host {
	read := func(p string) string { b, _ := os.ReadFile(p); return strings.TrimSpace(string(b)) }
	return host{kernel: read("/proc/sys/kernel/osrelease"), apparmor: read("/proc/sys/kernel/apparmor_restrict_unprivileged_userns"),
		clone: read("/proc/sys/kernel/unprivileged_userns_clone"), maxNS: read("/proc/sys/user/max_user_namespaces")}
}

// older reports whether the kernel is older than major.minor.
func (h host) older(major, minor int) bool {
	parts := strings.SplitN(h.kernel, ".", 3)
	if len(parts) < 2 {
		return false
	}
	a, err1 := strconv.Atoi(parts[0])
	b, err2 := strconv.Atoi(strings.TrimRightFunc(parts[1], func(r rune) bool { return r < '0' || r > '9' }))
	return err1 == nil && err2 == nil && (a < major || a == major && b < minor)
}

// explain turns the error of a sandbox that did not start into what to do about it.
// The raw error stays at the end, for whoever needs it.
func explain(raw string, h host) string {
	denied := strings.Contains(raw, "operation not permitted") || strings.Contains(raw, "permission denied")
	var why string
	switch {
	case h.older(5, 12):
		why = fmt.Sprintf("This machine runs Linux %s. The sandbox needs Linux 5.12 or newer; update the kernel.", h.kernel)
	case h.maxNS == "0":
		why = "User namespaces are turned off (user.max_user_namespaces is 0). Turn them on with:\n" +
			"  sudo sysctl -w user.max_user_namespaces=15000\n" +
			"and keep it after a restart with a line user.max_user_namespaces=15000 in /etc/sysctl.d/60-zmora.conf"
	case h.clone == "0":
		why = "User namespaces are turned off for users other than root (kernel.unprivileged_userns_clone is 0). Turn them on with:\n" +
			"  sudo sysctl -w kernel.unprivileged_userns_clone=1\n" +
			"and keep it after a restart with a line kernel.unprivileged_userns_clone=1 in /etc/sysctl.d/60-zmora.conf"
	case h.apparmor == "1" && denied:
		exe, _ := os.Executable()
		why = "AppArmor does not let programs use user namespaces unless a profile allows it, as on Ubuntu 23.10 and later. " +
			"Allow it for this program alone by writing this to /etc/apparmor.d/zmora:\n" +
			"  abi <abi/4.0>,\n  include <tunables/global>\n  profile zmora " + exe + " flags=(unconfined) {\n    userns,\n  }\n" +
			"then run: sudo apparmor_parser -r /etc/apparmor.d/zmora\n" +
			"(Or for every program, which is less safe: sudo sysctl -w kernel.apparmor_restrict_unprivileged_userns=0)"
	case strings.Contains(raw, "overlay:"):
		why = "The overlay file system did not mount. The sandbox needs overlay with the userxattr option, which Linux has since 5.11, " +
			"and the hand's folder on a file system that keeps user extended attributes (ext4, xfs or btrfs; not tmpfs before Linux 6.6, nor NFS). " +
			"Check that the overlay module is loaded: sudo modprobe overlay"
	case strings.Contains(raw, "function not implemented"):
		why = fmt.Sprintf("The kernel (Linux %s) lacks a call the sandbox needs. It needs Linux 5.12 or newer.", h.kernel)
	case denied:
		why = "The kernel refused to let this program set up its own namespaces. If it runs in a container, the container has to allow " +
			"user namespaces (for Docker: --security-opt seccomp=unconfined --security-opt apparmor=unconfined, or run the hand outside it)."
	default:
		return raw
	}
	return why + "\n(what the kernel said: " + raw + ")"
}
