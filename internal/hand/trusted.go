package hand

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// Trusted execution: the owner's own work on their own machine. No jail: the
// command runs as the service user, with the host network (internet, LAN and
// loopback), the real filesystem, home and environment, starting in the
// workspace folder. Write scope, copies, busy pins and merging do not apply;
// what it writes is written.
//
// Two carve-outs stay even then, masked in a mount namespace of its own (the
// rest of the filesystem is the host's, untouched):
//
//   - the daemon's private paths (Options.Private: the data folder, keys and
//     backups, as the local hand is told at start) and this hand's own state;
//   - other people's folders in the workspace (Request.Hide/Keep, and the
//     people/ folder beside the task's own).
//
// If masking cannot be set up in this environment (an unprivileged
// container may refuse the mounts), the owner's command still runs, unmasked,
// and the step says so plainly: this is the owner's own machine, not a
// zero-trust boundary, and a carve-out that cannot be made must not become a
// wall. Masking is used whenever the environment supports it. A hand only
// honours Trusted when its own configuration
// allows it (Options.AllowTrusted: the local hand by default, a remote hand
// only when explicitly configured); otherwise the call runs sandboxed and
// says so in what was refused.
//
// Honest limits: masking hides those paths, it is not a jail. A trusted
// command can read the rest of what the service user can read, use the whole
// network, and start long-lived processes (the timeout ends the call's
// process group). As the same user it could also inspect the daemon's own
// processes; masking is a path carve-out, not a boundary against the owner
// themself. It runs in a user namespace so it can mask, which means setuid
// helpers such as sudo do not gain anything inside it; root is the
// root_command tool through the host helper, asked for by name.

const trustedArg = "zmora-trusted" // argv[0] of what masks, then becomes the shell

// DefaultTrustedLimits are raised over the sandbox's: a trusted command is
// the owner's own work. Processes count against the whole service user here,
// not a namespace of its own, so the number is generous.
var DefaultTrustedLimits = Limits{Processes: 16384, MemoryMB: 16384, FileMB: 16384, TmpMB: 16384}

func (l Limits) orTrustedDefault() Limits {
	d := DefaultTrustedLimits
	if l.Processes > 0 {
		d.Processes = l.Processes
	}
	if l.MemoryMB > 0 {
		d.MemoryMB = l.MemoryMB
	}
	if l.FileMB > 0 {
		d.FileMB = l.FileMB
	}
	if l.TmpMB > 0 {
		d.TmpMB = l.TmpMB
	}
	return d
}

// maskSpec is what the masking child is told: folders and files to hide, and
// folders to bind back inside a hidden one (the task's own people's folder).
type maskSpec struct {
	Hide    []string          `json:"hide"`              // absolute paths
	Keep    map[string]string `json:"keep,omitempty"`    // inside a hidden folder: path -> real path
	Given   string            `json:"given,omitempty"`   // folder of attached files, shown at /given if it exists
	Outputs string            `json:"outputs,omitempty"` // task outputs, shown at /tmp/outputs if it exists
	Command string            `json:"command"`
	Limits  Limits            `json:"limits"`
}

// masks works out what a trusted call must not see.
func (s *Server) masks(req Request) maskSpec {
	hide := []string{s.state}
	hide = append(hide, s.opt.Private...)
	// The host helper's socket: root is asked for by name through the daemon
	// (a card, or approve-all/YOLO), never by connecting to it directly.
	if _, err := os.Stat("/run/zmora-host.sock"); err == nil {
		hide = append(hide, "/run/zmora-host.sock")
	}
	keep := map[string]string{}
	// Other people's folders: what the daemon said to hide, and the people/
	// folder generally, keeping only the task's own person's folder.
	people := filepath.Join(s.work, "people")
	own := ""
	if parts := strings.Split(filepath.ToSlash(req.Dir), "/"); len(parts) >= 2 && parts[0] == "people" {
		own = filepath.Join(people, parts[1])
	}
	if req.Hide != "" {
		hide = append(hide, filepath.Join(s.work, filepath.FromSlash(req.Hide)))
		for _, k := range req.Keep {
			p := filepath.Join(s.work, filepath.FromSlash(k))
			keep[p] = p
		}
	} else if _, err := os.Stat(people); err == nil {
		hide = append(hide, people)
		if own != "" {
			keep[own] = own
		}
	}
	// A mask inside the task's own folder would hide its work; the daemon's
	// private paths are checked apart from the workspace at start, and a
	// person's own folder is kept above, so only drop exact duplicates.
	slices.Sort(hide)
	hide = slices.Compact(hide)
	return maskSpec{Hide: hide, Keep: keep}
}

// trustedShell runs one shell or network_shell command on the host.
func (s *Server) trustedShell(req Request, command string) runner {
	spec := s.masks(req)
	spec.Command, spec.Limits = command, s.opt.TrustedLimits.orTrustedDefault()
	if len(req.Given) > 0 {
		spec.Given = filepath.Join(os.TempDir(), "zmora-given-"+req.Task) // real path, also bound at /given when that exists
	}
	dir := filepath.Join(s.work, filepath.FromSlash(req.Dir))
	return func(ctx context.Context, out io.Writer, _ func() bool) result {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return result{code: 1, err: err.Error()}
		}
		// Attached files: materialise them where the prompt says (/given is
		// bound over it in the mask namespace when the mount point exists;
		// either way the real folder is named in the environment).
		env := scrubSecretEnv(os.Environ())
		env = append(env, "ZMORA_WORK="+s.work, "ZMORA_TRUSTED=1")
		if spec.Given != "" {
			if err := s.materialiseGiven(req, spec.Given); err != nil {
				return result{code: 1, err: err.Error()}
			}
			env = append(env, "ZMORA_GIVEN="+spec.Given)
		}
		// Long output is shared at /tmp/outputs/<call>.txt in the jail; on the
		// host that folder is the real /tmp/outputs, made here if needed.
		outputs := filepath.Join(os.TempDir(), "outputs")
		if os.MkdirAll(outputs, 0o755) == nil {
			spec.Outputs = filepath.Join(s.taskTmp("", req.Task), "outputs")
			os.MkdirAll(spec.Outputs, 0o700)
		}
		r, err := maskedRunner(ctx, spec, dir, env, out)
		if err == nil {
			return r
		}
		// Masking is a carve-out, not a gate: where the environment cannot
		// make the mounts, the owner's command runs unmasked and the step
		// records that, instead of refusing the owner's own work.
		r = runUnmasked(ctx, spec, dir, env, out)
		r.notes = append(r.notes, "private paths could not be masked in this environment ("+err.Error()+"), so this trusted command ran unmasked")
		return r
	}
}

// materialiseGiven copies attached files into a real folder for a trusted
// command, with the names the prompt promises.
func (s *Server) materialiseGiven(req Request, dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	for _, g := range req.Given {
		src := filepath.Join(s.state, "given", g.Sum)
		b, err := os.ReadFile(src)
		if err != nil {
			return fmt.Errorf("attached file %s is not here any more", g.Name)
		}
		name := filepath.Base(g.Name)
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
			return err
		}
		if b, err := os.ReadFile(src + ".txt"); err == nil && len(b) > 0 {
			os.WriteFile(filepath.Join(dir, name+".txt"), b, 0o600)
		}
	}
	return nil
}

// runMasked starts this program again in a user+mount namespace; it masks,
// drops its capabilities, and becomes the shell under the trusted limits.
func runMasked(ctx context.Context, spec maskSpec, dir string, env []string, out io.Writer) (result, error) {
	uid, gid := os.Getuid(), os.Getgid()
	c := exec.CommandContext(ctx, "/proc/self/exe")
	c.Args = []string{trustedArg}
	c.Dir, c.Env, c.Stdout, c.Stderr = dir, env, out, out
	c.SysProcAttr = &syscall.SysProcAttr{
		Cloneflags:  syscall.CLONE_NEWUSER | syscall.CLONE_NEWNS,
		UidMappings: []syscall.SysProcIDMap{{ContainerID: uid, HostID: uid, Size: 1}},
		GidMappings: []syscall.SysProcIDMap{{ContainerID: gid, HostID: gid, Size: 1}},
		Setpgid:     true,
		// The masking child keeps the service user's uid, so without ambient
		// capabilities it holds none across exec and every mount is refused
		// (the sandbox sets these for the same reason). They are cleared
		// before the shell starts.
		AmbientCaps: []uintptr{unix.CAP_SYS_ADMIN, unix.CAP_DAC_OVERRIDE},
	}
	specIn, specW, err := os.Pipe()
	if err != nil {
		return result{}, err
	}
	repR, repW, err := os.Pipe()
	if err != nil {
		specIn.Close()
		specW.Close()
		return result{}, err
	}
	c.ExtraFiles = []*os.File{specIn, repW}
	c.Cancel = func() error { return syscall.Kill(-c.Process.Pid, syscall.SIGKILL) }
	if err := c.Start(); err != nil {
		specIn.Close()
		specW.Close()
		repR.Close()
		repW.Close()
		return result{}, err
	}
	specIn.Close()
	repW.Close()
	json.NewEncoder(specW).Encode(spec)
	specW.Close()
	var rep jailReport
	json.NewDecoder(repR).Decode(&rep)
	repR.Close()
	err = c.Wait()
	if rep.Error != "" {
		return result{}, errors.New(rep.Error)
	}
	if ctx.Err() != nil {
		return result{code: -1, err: ctx.Err().Error()}, nil
	}
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return result{code: ee.ExitCode()}, nil
		}
		return result{code: 1, err: err.Error()}, nil
	}
	return result{}, nil
}

// maskedRunner is runMasked, replaceable in tests to simulate an environment
// where the mounts are refused.
var maskedRunner = runMasked

// runUnmasked runs a trusted command directly on the host, under the trusted
// limits, when masking could not be set up. No namespace, no carve-outs: the
// owner's work on the owner's machine.
func runUnmasked(ctx context.Context, spec maskSpec, dir string, env []string, out io.Writer) result {
	c := exec.CommandContext(ctx, "/proc/self/exe")
	c.Args = spec.Limits.args(spec.Command)
	c.Dir, c.Env, c.Stdout, c.Stderr = dir, env, out, out
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	c.Cancel = func() error { return syscall.Kill(-c.Process.Pid, syscall.SIGKILL) }
	c.WaitDelay = 2 * time.Second
	err := c.Run()
	if ctx.Err() != nil {
		return result{code: -1, err: ctx.Err().Error()}
	}
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return result{code: ee.ExitCode()}
		}
		return result{code: 1, err: err.Error()}
	}
	return result{}
}

// trustedInit is the masking child: hide the private paths, bind back what
// is kept and the attached files, drop capabilities, become the shell.
// It never returns on success.
func trustedInit() {
	in, out := os.NewFile(3, "spec"), os.NewFile(4, "report")
	unix.CloseOnExec(3)
	unix.CloseOnExec(4)
	report := func(err error) {
		json.NewEncoder(out).Encode(jailReport{Error: err.Error()})
		out.Close()
		os.Exit(125)
	}
	var spec maskSpec
	if err := json.NewDecoder(in).Decode(&spec); err != nil {
		report(err)
	}
	in.Close()
	if err := mask(spec); err != nil {
		report(err)
	}
	json.NewEncoder(out).Encode(jailReport{})
	out.Close()
	// No capabilities, no new privileges: the shell is the service user.
	unix.Prctl(unix.PR_CAP_AMBIENT, unix.PR_CAP_AMBIENT_CLEAR_ALL, 0, 0, 0)
	unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0)
	for cap := 0; cap < 64; cap++ {
		unix.Prctl(unix.PR_CAPBSET_DROP, uintptr(cap), 0, 0, 0)
	}
	cmd := exec.Command("/proc/self/exe")
	cmd.Args = spec.Limits.args(spec.Command)
	cmd.Stdout, cmd.Stderr, cmd.Stdin = os.Stdout, os.Stderr, os.Stdin
	cmd.Env = scrubSecretEnv(os.Environ())
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			os.Exit(ee.ExitCode())
		}
		fmt.Fprintln(os.Stderr, "zmora: the trusted command could not start:", err)
		os.Exit(126)
	}
	os.Exit(0)
}

// mask hides each path in this mount namespace. A folder gets an empty
// read-only tmpfs over it; a file gets /dev/null read-only over it. Kept
// folders are bound back from file descriptors opened before hiding, as in
// the jail. Anything that cannot be masked is an error, and the caller then
// runs the owner's command unmasked, saying so (see trustedShell).
func mask(spec maskSpec) error {
	if err := unix.Mount("", "/", "", unix.MS_REC|unix.MS_PRIVATE, ""); err != nil {
		return fmt.Errorf("mounts could not be made private: %w", err)
	}
	type kept struct {
		at string
		fd int
	}
	var keeps []kept
	// Attached files and task outputs live under paths that get masked;
	// hold them open first and bind from the descriptor.
	openFirst := map[string]int{}
	for _, p := range []string{spec.Given, spec.Outputs} {
		if p == "" {
			continue
		}
		if fd, err := unix.Open(p, unix.O_PATH|unix.O_CLOEXEC, 0); err == nil {
			openFirst[p] = fd
		}
	}
	defer func() {
		for _, fd := range openFirst {
			unix.Close(fd)
		}
	}()
	for at := range spec.Keep {
		fd, err := unix.Open(at, unix.O_PATH|unix.O_CLOEXEC, 0)
		if err != nil {
			if os.IsNotExist(err) {
				continue // nothing there to keep
			}
			return err
		}
		keeps = append(keeps, kept{at, fd})
	}
	for _, p := range spec.Hide {
		st, err := os.Stat(p)
		if err != nil {
			if os.IsNotExist(err) {
				continue // not there: nothing to hide
			}
			return err
		}
		if st.IsDir() {
			if err := unix.Mount("tmpfs", p, "tmpfs", unix.MS_NOSUID|unix.MS_NODEV, "mode=000"); err != nil {
				return fmt.Errorf("%s could not be masked: %w", p, err)
			}
		} else {
			if err := unix.Mount("/dev/null", p, "", unix.MS_BIND, ""); err != nil {
				return fmt.Errorf("%s could not be masked: %w", p, err)
			}
			unix.Mount("", p, "", unix.MS_BIND|unix.MS_REMOUNT|unix.MS_RDONLY, "")
		}
	}
	for _, k := range keeps {
		if err := os.MkdirAll(k.at, 0o755); err != nil {
			return err
		}
		src := fmt.Sprintf("/proc/self/fd/%d", k.fd)
		if err := unix.Mount(src, k.at, "", unix.MS_BIND|unix.MS_REC, ""); err != nil {
			return fmt.Errorf("%s could not be shown again: %w", k.at, err)
		}
		unix.Close(k.fd)
	}
	// Attached files at /given and long output at /tmp/outputs, when those
	// mount points exist on the host. If they do not, ZMORA_GIVEN names the
	// real folder and /tmp/outputs is the host's own (see trustedShell).
	if spec.Given != "" {
		if st, err := os.Stat("/given"); err == nil && st.IsDir() {
			src := spec.Given
			if fd, ok := openFirst[spec.Given]; ok {
				src = fmt.Sprintf("/proc/self/fd/%d", fd)
			}
			if err := unix.Mount(src, "/given", "", unix.MS_BIND|unix.MS_REC, ""); err == nil {
				unix.Mount("", "/given", "", unix.MS_BIND|unix.MS_REMOUNT|unix.MS_RDONLY|unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC, "")
			}
		}
	}
	if spec.Outputs != "" {
		if st, err := os.Stat("/tmp/outputs"); err == nil && st.IsDir() {
			src := spec.Outputs
			if fd, ok := openFirst[spec.Outputs]; ok {
				src = fmt.Sprintf("/proc/self/fd/%d", fd)
			}
			unix.Mount(src, "/tmp/outputs", "", unix.MS_BIND|unix.MS_REC, "")
		}
	}
	return nil
}

// scrubSecretEnv drops secret-shaped variables (*_KEY, *_TOKEN,
// *_SECRET*, *_PASSWORD*) from a trusted shell's environment. The
// command runs as the service user on the owner's machine, but a
// helper model talked into echoing its environment, or sending it
// out, should not find the daemon's or the owner's keys sitting in
// it. Ordinary variables pass through untouched.
func scrubSecretEnv(env []string) []string {
	out := env[:0:0]
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		up := strings.ToUpper(name)
		if strings.HasSuffix(up, "_KEY") || strings.HasSuffix(up, "_TOKEN") ||
			strings.Contains(up, "_SECRET") || strings.Contains(up, "_PASSWORD") {
			continue
		}
		out = append(out, kv)
	}
	return out
}
