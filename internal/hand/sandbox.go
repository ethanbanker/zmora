package hand

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"

	"zmora/internal/core"
)

// A shell command runs in its own kernel namespaces:
//   - it sees system directories read-only, its workspace, and nothing else of
//     the machine: no home directory, no sockets, no other processes
//   - it can write to its scope and to a private /tmp; other changes to the
//     workspace land in an overlay that is thrown away and reported
//   - it has no network unless a person approved this exact command
//   - when it ends, everything it started ends too
//
// This stops accidents and invented side effects. It is not a claim to hold
// against someone with a kernel exploit.

const (
	sandboxArg = "zmora-sandbox" // argv[0] of the process that sets it up
	workdirEnv = "ZMORA_WORK"
)

// Systems lists what every command may read. Links are recreated as links.
var system = []string{"/usr", "/bin", "/sbin", "/lib", "/lib32", "/lib64", "/etc", "/opt"}

type jail struct {
	Root    string   `json:"root"`    // empty directory to build the new root on
	Work    string   `json:"work"`    // workspace, same path inside and outside
	Write   []string `json:"write"`   // paths relative to Work
	Layer   string   `json:"layer"`   // where discarded or merged writes go; "" when all of Work is writable
	Tmp     string   `json:"tmp"`     // becomes /tmp
	Home    string   `json:"home"`    // path of the home directory inside
	Show    []string `json:"show"`    // extra paths to make readable
	Network bool     `json:"network"` // share the machine's network
	Hide    string   `json:"hide"`    // folder of Work that is empty inside, but for Keep
	Keep    []string `json:"keep"`
	Command string   `json:"command"`
	Limits  Limits   `json:"limits"`
	Repos   []string `json:"repos"` // git folders of Work; see git.go

	Files []core.File `json:"files"` // of Work, which must hold exactly this
	Busy  []string    `json:"busy"`  // parts of Work that are read-only for now

	Given []shown `json:"given,omitempty"` // see given.go
	Read  bool    `json:"read,omitempty"`  // instead of Command: make text of the one in Given

	Browser []string `json:"browser,omitempty"` // instead of Command: a browser and its arguments; see browser.go
}

// unchanged looks where the command will, so at the task's own copy if it has one.
func (j *jail) unchanged() error {
	for _, f := range j.Files {
		r, err := os.Open(filepath.Join(j.Work, f.Path))
		if err != nil {
			return fmt.Errorf("%s is not there any more; ask again", f.Path)
		}
		h := sha256.New()
		_, err = io.Copy(h, r)
		r.Close()
		if err != nil {
			return err
		}
		if hex.EncodeToString(h.Sum(nil)) != f.Sum {
			return fmt.Errorf("%s was changed after a person had seen it; ask again", f.Path)
		}
	}
	return nil
}

type jailReport struct {
	Blocked int    `json:"blocked"` // connection attempts with no route out
	Unheard int    `json:"unheard"` // connections to this machine that nobody answered
	Error   string `json:"error,omitempty"`
}

// Init must be called first in main. In a sandbox process it never returns.
func Init() {
	if len(os.Args) > 0 && os.Args[0] == limitArg {
		limited()
	}
	if len(os.Args) > 0 && os.Args[0] == readArg {
		reader()
	}
	if len(os.Args) > 0 && os.Args[0] == trustedArg {
		trustedInit()
	}
	if len(os.Args) == 0 || os.Args[0] != sandboxArg {
		return
	}
	runtime.LockOSThread()
	in, out := os.NewFile(3, "spec"), os.NewFile(4, "report")
	unix.CloseOnExec(3)
	unix.CloseOnExec(4)
	report := func(r jailReport) { json.NewEncoder(out).Encode(r); out.Close() }
	var j jail
	err := json.NewDecoder(in).Decode(&j)
	in.Close()
	if err == nil {
		err = j.enter()
	}
	if err == nil {
		err = j.unchanged()
	}
	if err != nil {
		report(jailReport{Error: err.Error()})
		os.Exit(125)
	}
	cmd := exec.Command("/proc/self/exe")
	cmd.Args = j.Limits.args(j.Command)
	if j.Read {
		cmd.Args = []string{readArg}
	}
	if len(j.Browser) > 0 {
		if cmd, err = j.browser(); err != nil {
			report(jailReport{Error: err.Error()})
			os.Exit(125)
		}
	}
	cmd.Dir = j.Work
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	cmd.Env = os.Environ()
	err = cmd.Run()
	r := jailReport{}
	if !j.Network {
		r.Blocked, r.Unheard = noRoutes(), counted("Tcp:", "AttemptFails")
	}
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		r.Error = err.Error()
	}
	report(r)
	code := 125
	if cmd.ProcessState != nil {
		code = cmd.ProcessState.ExitCode()
		if ws, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			code = 128 + int(ws.Signal())
		}
	}
	os.Exit(code) // init of the pid namespace: the kernel kills whatever is left
}

// gitEnv outranks what a repository says about programs to run. A repository in the
// workspace may have been set up by another task, or by another person.
var gitEnv = func() []string {
	set := [][2]string{{"core.hooksPath", "/dev/null"}, {"core.fsmonitor", "false"}, {"core.sshCommand", "ssh"},
		{"core.askPass", "true"}, {"core.gitProxy", ""}, {"credential.helper", ""}, {"protocol.ext.allow", "never"},
		{"commit.gpgSign", "false"}, {"tag.gpgSign", "false"}, {"push.gpgSign", "false"}, {"diff.external", ""}}
	env := []string{"GIT_TERMINAL_PROMPT=0", fmt.Sprintf("GIT_CONFIG_COUNT=%d", len(set))}
	for i, s := range set {
		env = append(env, fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", i, s[0]), fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", i, s[1]))
	}
	return env
}()

func (j *jail) command() *exec.Cmd {
	c := exec.Command("/proc/self/exe")
	c.Args = []string{sandboxArg}
	c.Dir = "/"
	c.Env = []string{"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", "HOME=" + j.Home,
		"LANG=C.UTF-8", "TMPDIR=/tmp", workdirEnv + "=" + j.Work}
	c.Env = append(c.Env, gitEnv...)
	if v := os.Getenv("GORACE"); v != "" { // race-detector builds sleep 1 s at exit unless told not to
		c.Env = append(c.Env, "GORACE="+v)
	}
	flags := unix.CLONE_NEWUSER | unix.CLONE_NEWNS | unix.CLONE_NEWPID | unix.CLONE_NEWIPC
	if !j.Network {
		flags |= unix.CLONE_NEWNET
	}
	c.SysProcAttr = &syscall.SysProcAttr{
		Setpgid:     true,
		Pdeathsig:   syscall.SIGKILL, // nothing keeps running without a hand watching it
		Cloneflags:  uintptr(flags),
		UidMappings: []syscall.SysProcIDMap{{ContainerID: os.Getuid(), HostID: os.Getuid(), Size: 1}},
		GidMappings: []syscall.SysProcIDMap{{ContainerID: os.Getgid(), HostID: os.Getgid(), Size: 1}},
		AmbientCaps: []uintptr{unix.CAP_SYS_ADMIN, unix.CAP_NET_ADMIN, unix.CAP_DAC_OVERRIDE},
	}
	return c
}

func (j *jail) enter() error {
	if err := unix.Mount("", "/", "", unix.MS_REC|unix.MS_PRIVATE, ""); err != nil {
		return fmt.Errorf("private mounts: %w", err)
	}
	if err := unix.Mount("zmora", j.Root, "tmpfs", unix.MS_NOSUID|unix.MS_NODEV, "mode=755,size=1m"); err != nil {
		return fmt.Errorf("root: %w", err)
	}
	at := func(p string) string { return filepath.Join(j.Root, p) }

	steps := []func() error{
		func() error { return j.dev(at) },
		func() error {
			os.MkdirAll(at("/proc"), 0o755)
			return unix.Mount("proc", at("/proc"), "proc", unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC, "")
		},
		func() error { return bind(j.Tmp, at("/tmp"), true) },
		func() error {
			home := filepath.Join(j.Tmp, ".home")
			if err := os.MkdirAll(home, 0o700); err != nil {
				return err
			}
			return bind(home, at(j.Home), true)
		},
	}
	for _, p := range append(append([]string{}, system...), j.Show...) {
		steps = append(steps, func() error { return show(p, at(p)) })
	}
	steps = append(steps, func() error { return j.workspace(at(j.Work)) }, func() error { return j.showGiven(at) }, loopback)
	for _, f := range steps {
		if err := f(); err != nil {
			return err
		}
	}

	if err := unix.Chdir(j.Root); err != nil {
		return err
	}
	if err := unix.PivotRoot(".", "."); err != nil {
		return fmt.Errorf("pivot_root: %w", err)
	}
	if err := unix.Unmount(".", unix.MNT_DETACH); err != nil {
		return fmt.Errorf("detach old root: %w", err)
	}
	if err := unix.MountSetattr(unix.AT_FDCWD, "/", 0, &unix.MountAttr{Attr_set: unix.MOUNT_ATTR_RDONLY}); err != nil {
		return fmt.Errorf("read-only root: %w", err)
	}
	if err := unix.Chdir("/"); err != nil {
		return err
	}
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return err
	}
	// Not root in here and nothing ambient, so the command starts without capabilities.
	return unix.Prctl(unix.PR_CAP_AMBIENT, unix.PR_CAP_AMBIENT_CLEAR_ALL, 0, 0, 0)
}

func readOnly(p string) error {
	return unix.MountSetattr(unix.AT_FDCWD, p, unix.AT_RECURSIVE,
		&unix.MountAttr{Attr_set: unix.MOUNT_ATTR_RDONLY | unix.MOUNT_ATTR_NOSUID | unix.MOUNT_ATTR_NODEV})
}

// bind mounts src on dst, creating dst.
func bind(src, dst string, write bool) error {
	fi, err := os.Stat(src)
	if err != nil {
		return err
	}
	if fi.IsDir() {
		err = os.MkdirAll(dst, 0o755)
	} else if err = os.MkdirAll(filepath.Dir(dst), 0o755); err == nil {
		var f *os.File
		if f, err = os.OpenFile(dst, os.O_CREATE, 0o644); err == nil {
			f.Close()
		}
	}
	if err != nil {
		return err
	}
	if err := unix.Mount(src, dst, "", unix.MS_BIND|unix.MS_REC, ""); err != nil {
		return fmt.Errorf("bind %s: %w", src, err)
	}
	if !write {
		if err := readOnly(dst); err != nil {
			return fmt.Errorf("make %s read-only: %w", src, err)
		}
	}
	return nil
}

func show(p, dst string) error {
	fi, err := os.Lstat(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		to, err := os.Readlink(p)
		if err != nil {
			return err
		}
		os.MkdirAll(filepath.Dir(dst), 0o755)
		return os.Symlink(to, dst)
	}
	return bind(p, dst, false)
}

func (j *jail) dev(at func(string) string) error {
	if err := os.MkdirAll(at("/dev"), 0o755); err != nil {
		return err
	}
	for _, d := range []string{"null", "zero", "full", "random", "urandom", "tty"} {
		if _, err := os.Stat("/dev/" + d); err != nil {
			continue
		}
		if err := bind("/dev/"+d, at("/dev/"+d), true); err != nil {
			return err
		}
	}
	for name, to := range map[string]string{"fd": "/proc/self/fd", "stdin": "/proc/self/fd/0", "stdout": "/proc/self/fd/1", "stderr": "/proc/self/fd/2"} {
		if err := os.Symlink(to, at("/dev/"+name)); err != nil {
			return err
		}
	}
	os.Mkdir(at("/dev/shm"), 0o755)
	return unix.Mount("shm", at("/dev/shm"), "tmpfs", unix.MS_NOSUID|unix.MS_NODEV, "mode=1777,size=256m")
}

func (j *jail) workspace(dst string) error {
	if err := j.mountWork(dst); err != nil {
		return err
	}
	if j.Hide != "" {
		if err := j.hide(dst); err != nil {
			return err
		}
	}
	if err := pinRepos(dst, j.Repos); err != nil { // over everything else
		return err
	}
	for _, p := range j.Busy {
		// With the folders above it, or one of those could be moved away.
		if err := pinAbove(dst, p); err != nil {
			return err
		}
		if err := pin(dst, path.Clean(p), false); err != nil && !errors.Is(err, unix.ENOENT) {
			return fmt.Errorf("%s, which another task writes: %w", p, err)
		}
	}
	return nil
}

// hide puts an empty folder over one that is not for this call. What is kept is
// taken from the workspace as this call has it, so its scope still holds there.
func (j *jail) hide(dst string) error {
	fd, err := openBeneath(dst, j.Hide)
	if errors.Is(err, unix.ENOENT) {
		return nil
	} else if err != nil {
		return fmt.Errorf("hide %s: %w", j.Hide, err)
	}
	unix.Close(fd)
	keep := map[string]int{}
	for _, k := range j.Keep {
		// O_PATH beneath the workspace: a link cannot make it another person's folder.
		fd, err := openBeneath(dst, k)
		if errors.Is(err, unix.ENOENT) {
			continue
		} else if err != nil {
			return fmt.Errorf("keep %s: %w", k, err)
		}
		defer unix.Close(fd)
		keep[k] = fd
	}
	over := filepath.Join(dst, j.Hide)
	if err := unix.Mount("hidden", over, "tmpfs", unix.MS_NOSUID|unix.MS_NODEV, "mode=755,size=1m"); err != nil {
		return fmt.Errorf("hide %s: %w", j.Hide, err)
	}
	for k, fd := range keep {
		if err := bind(fmt.Sprintf("/proc/self/fd/%d", fd), filepath.Join(dst, k), true); err != nil {
			return fmt.Errorf("keep %s: %w", k, err)
		}
	}
	// Writing here fails instead of vanishing with the mount.
	return unix.MountSetattr(unix.AT_FDCWD, over, 0, &unix.MountAttr{Attr_set: unix.MOUNT_ATTR_RDONLY})
}

func (j *jail) mountWork(dst string) error {
	if j.Layer == "" {
		return bind(j.Work, dst, true)
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	opts := fmt.Sprintf("lowerdir=%s,upperdir=%s,workdir=%s,userxattr", j.Work, filepath.Join(j.Layer, "up"), filepath.Join(j.Layer, "wk"))
	if err := unix.Mount("overlay", dst, "overlay", unix.MS_NOSUID|unix.MS_NODEV, opts); err != nil {
		return fmt.Errorf("overlay: %w", err)
	}
	// Directories in scope are the real ones, so long jobs write in place. Files,
	// and paths that do not exist yet, are carried over from the overlay later.
	for _, w := range j.Write {
		// O_PATH beneath the workspace: a link planted earlier cannot widen the scope.
		fd, err := openBeneath(j.Work, w)
		if errors.Is(err, unix.ENOENT) {
			continue
		} else if err != nil {
			return fmt.Errorf("scope %s: %w", w, err)
		}
		var st unix.Stat_t
		err = unix.Fstat(fd, &st)
		if err == nil && st.Mode&unix.S_IFMT == unix.S_IFDIR {
			err = unix.Mount(fmt.Sprintf("/proc/self/fd/%d", fd), filepath.Join(dst, w), "", unix.MS_BIND|unix.MS_REC, "")
		}
		unix.Close(fd)
		if err != nil {
			return fmt.Errorf("scope %s: %w", w, err)
		}
	}
	return nil
}

func openBeneath(dir, rel string) (int, error) {
	d, err := unix.Open(dir, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, err
	}
	defer unix.Close(d)
	return unix.Openat2(d, rel, &unix.OpenHow{Flags: unix.O_PATH | unix.O_CLOEXEC, Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS})
}

// loopback comes up so a test can talk to a server it started itself.
func loopback() error {
	s, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer unix.Close(s)
	req, err := unix.NewIfreq("lo")
	if err != nil {
		return err
	}
	if err := unix.IoctlIfreq(s, unix.SIOCGIFFLAGS, req); err != nil {
		return err
	}
	if req.Uint16()&unix.IFF_UP != 0 {
		return nil // the machine's own, for a command with network
	}
	req.SetUint16(req.Uint16() | unix.IFF_UP)
	return unix.IoctlIfreq(s, unix.SIOCSIFFLAGS, req)
}

// noRoutes is how many packets or connections had nowhere to go. In a network
// namespace with only loopback that is every attempt to reach another machine.
func noRoutes() int {
	n := counted("Ip:", "OutNoRoutes")
	if b, err := os.ReadFile("/proc/self/net/snmp6"); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if w := strings.Fields(l); len(w) == 2 && w[0] == "Ip6OutNoRoutes" {
				x, _ := strconv.Atoi(w[1])
				n += x
			}
		}
	}
	return n
}

// counted is one of the kernel's counters for this network namespace.
func counted(group, name string) int {
	b, _ := os.ReadFile("/proc/self/net/snmp")
	var head []string
	for _, l := range strings.Split(string(b), "\n") {
		w := strings.Fields(l)
		if len(w) == 0 || w[0] != group {
			continue
		}
		if head == nil {
			head = w
			continue
		}
		for i, h := range head {
			if h == name && i < len(w) {
				n, _ := strconv.Atoi(w[i])
				return n
			}
		}
	}
	return 0
}
