package hand

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"zmora/internal/core"
)

type result struct {
	code    int
	err     string
	refused []string
	notes   []string // plain facts about how it ran (e.g. masking degraded)
	kept    []string // by Spare
	landed  bool     // its files are in the workspace, so a stop came too late
	lost    bool     // it broke off where it may have done something
}

type runner func(ctx context.Context, out io.Writer, stopped func() bool) result

// realDir makes a directory and resolves links in its path.
func realDir(p string, mode os.FileMode) (string, error) {
	if err := os.MkdirAll(p, mode); err != nil {
		return "", err
	}
	p, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(p)
}

var taskRE = regexp.MustCompile(`^[a-z0-9_]{1,40}$`)

// prepare checks a request in full before anything happens. A trusted call
// on a hand that does not allow trusted execution runs sandboxed instead,
// and says so: a remote hand defaults to the jail.
func (s *Server) prepare(id string, req Request) (runner, time.Duration, error) {
	if req.Trusted && req.Sandboxed {
		return nil, 0, errors.New("a call cannot be both trusted and sandboxed")
	}
	downgraded := req.Trusted && !s.opt.AllowTrusted
	if downgraded {
		req.Trusted, req.Sandboxed = false, true
	}
	run, timeout, err := s.prepareInner(id, req)
	if err != nil || !downgraded {
		return run, timeout, err
	}
	return func(ctx context.Context, out io.Writer, stopped func() bool) result {
		res := run(ctx, out, stopped)
		res.refused = append(res.refused, "this hand does not allow trusted execution, so the call ran sandboxed")
		return res
	}, timeout, nil
}

func (s *Server) prepareInner(id string, req Request) (runner, time.Duration, error) {
	if req.Hash != core.ApprovalHash(req.Tool, req.Class, req.Command, req.Input, req.Files...) {
		return nil, 0, errors.New("the request does not match its hash")
	}
	if req.Task != "" && !taskRE.MatchString(req.Task) {
		return nil, 0, errors.New("bad task id")
	}
	if _, _, ok := core.AccountOf(req.Command); ok {
		return account(req)
	}
	if _, _, _, _, ok := core.PluginOf(req.Command); ok || len(req.Command) == 2 && req.Command[0] == "plugin-test" {
		return s.plugin(id, req)
	}
	work, err := s.folder(req.Dir)
	if err != nil {
		return nil, 0, err
	}
	var write []string
	for _, w := range req.Write {
		w = path.Clean(w)
		if path.IsAbs(w) || w == ".." || strings.HasPrefix(w, "../") {
			return nil, 0, fmt.Errorf("scope %s is outside the workspace", w)
		}
		write = append(write, w)
	}
	def, own := core.Tool{}, false
	for _, t := range core.Builtins {
		if t.Name == req.Tool {
			def = t
		}
	}
	for _, t := range s.opt.Tools {
		if t.Name == req.Tool {
			def, own = t, true
		}
	}
	if def.Name == "" {
		return nil, 0, fmt.Errorf("unknown tool %q", req.Tool)
	}
	if def.Class != req.Class || strings.Join(def.Command, "\x00") != strings.Join(req.Command, "\x00") {
		return nil, 0, fmt.Errorf("the definition of %s has changed since this was asked for", req.Tool)
	}
	if def.From == FromBrowser {
		return s.browse(req)
	}
	if t := s.mcp[def.Name]; own && t != nil {
		return t.runner(req.Input), t.srv.timeout(), nil
	} else if own {
		return s.program(id, work, def, req.Input), defaultTimeout, nil
	}
	if isFileTool(req.Tool) || isMediaTool(req.Tool) && req.Tool != "transcribe" && req.Tool != "speak" {
		req.Write = write
		if isFileWrite(req.Tool) || mediaWrites(req.Tool) {
			if req.Land && !req.Copy {
				return nil, 0, errors.New("only a task's own copy can be brought into the workspace")
			}
			if req.Hide != "" && !req.Trusted {
				if work != s.work {
					return nil, 0, errors.New("only a call that works in the whole workspace can have a folder hidden")
				}
				if _, err := s.folder(req.Hide); err != nil {
					return nil, 0, err
				}
			}
		}
		if isMediaTool(req.Tool) {
			return s.mediaTool(work, req)
		}
		return s.fileTool(work, req)
	}
	if req.Tool == "web_get" {
		var in struct{ URL string }
		if err := json.Unmarshal(req.Input, &in); err != nil {
			return nil, 0, err
		}
		u, err := url.Parse(in.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
			return nil, 0, errors.New("web_get needs a plain http or https URL")
		}
		return webGet(u.String(), req.Trusted), 45 * time.Second, nil
	}
	var in ShellInput
	if req.Tool == "transcribe" || req.Tool == "speak" {
		// A local program does the work, through the same trusted or
		// sandboxed shell path as any command. Missing pieces are a
		// plain tool result, not a refusal to prepare.
		command, err := s.mediaShell(work, req)
		if err != nil {
			return func(ctx context.Context, out io.Writer, stopped func() bool) result {
				return result{code: 1, err: err.Error()}
			}, time.Minute, nil
		}
		in.Command = command
	} else if err := json.Unmarshal(req.Input, &in); err != nil || strings.TrimSpace(in.Command) == "" {
		return nil, 0, errors.New(`shell needs {"command": "..."}`)
	}
	timeout := defaultTimeout
	if in.TimeoutS > 0 && in.TimeoutS < int(defaultTimeout/time.Second) {
		timeout = time.Duration(in.TimeoutS) * time.Second
	}
	if req.Land && !req.Copy {
		return nil, 0, errors.New("only a task's own copy can be brought into the workspace")
	}
	req.Write = write
	for _, p := range req.Busy {
		if !filepath.IsLocal(p) {
			return nil, 0, fmt.Errorf("%s is outside the workspace", p)
		}
	}
	if req.Hide != "" && !req.Trusted {
		// There before the call, or it could be made by it.
		if work != s.work {
			return nil, 0, errors.New("only a call that works in the whole workspace can have a folder hidden")
		}
		if _, err := s.folder(req.Hide); err != nil {
			return nil, 0, err
		}
	}
	given, err := s.given(req.Given)
	if err != nil {
		return nil, 0, err
	}
	if req.Trusted {
		// On the host: no copy, overlay, write scope or merge. Given files
		// are materialised by the trusted runner itself.
		_ = given
		return s.trustedShell(req, in.Command), timeout, nil
	}
	return s.sandboxed(id, work, req, given, in.Command, req.Tool == "network_shell"), timeout, nil
}

// folder is where a call works. No link on the way there is followed: it could
// lead out of the part of the workspace the call is meant for.
func (s *Server) folder(dir string) (string, error) {
	if dir == "" {
		return s.work, nil
	}
	if !filepath.IsLocal(dir) {
		return "", fmt.Errorf("folder %s is outside the workspace", dir)
	}
	root, err := os.OpenRoot(s.work)
	if err != nil {
		return "", err
	}
	defer root.Close()
	at := ""
	for _, part := range strings.Split(filepath.Clean(dir), "/") {
		at = filepath.Join(at, part)
		if err := root.Mkdir(at, 0o755); err != nil && !errors.Is(err, os.ErrExist) {
			return "", err
		}
		if fi, err := root.Lstat(at); err != nil {
			return "", err
		} else if !fi.IsDir() {
			return "", fmt.Errorf("folder %s is not a directory", at)
		}
	}
	return filepath.Join(s.work, at), nil
}

func (s *Server) taskTmp(id, task string) string {
	if task == "" {
		return filepath.Join(s.state, "tmp", "call-"+id)
	}
	return filepath.Join(s.state, "tmp", task)
}

func (s *Server) sandboxed(id, work string, req Request, given []shown, command string, network bool) runner {
	return s.sandboxedWith(id, work, req, given, command, network, network, nil)
}

// sandboxedWith is sandboxed, with credential paths and a tmp preparation
// step decided separately: a plugin may have the network without ever
// seeing where keys live.
func (s *Server) sandboxedWith(id, work string, req Request, given []shown, command string, network, credentials bool, prepare func(tmp string) error) runner {
	task, write := req.Task, req.Write
	return func(ctx context.Context, out io.Writer, stopped func() bool) (res result) {
		fail := func(err error) result { return result{code: -1, err: "nothing was run: " + err.Error()} }
		tmp := s.taskTmp(id, task)
		if network {
			// A person approved the words of this command. Settings the task left in
			// its home would change what they do, so it starts with an empty one.
			tmp = s.taskTmp(id, "")
		}
		if err := os.MkdirAll(tmp, 0o700); err != nil {
			return fail(err)
		}
		if task == "" || network {
			defer removeAll(tmp)
		} else {
			now := time.Now()
			os.Chtimes(tmp, now, now) // see sweep
		}
		home, _ := os.UserHomeDir()
		if home == "" {
			home = "/home/worker"
		}
		j := jail{Root: filepath.Join(s.state, "root"), Work: work, Write: write, Tmp: tmp, Home: home,
			Show: append([]string{}, s.opt.Show...), Network: network, Command: command, Hide: req.Hide, Keep: req.Keep, Limits: s.opt.Limits, Files: req.Files, Busy: req.Busy, Given: given}
		if req.Copy {
			j.Busy = nil // it writes nothing real; see keepOwn
		}
		if credentials {
			j.Show = append(j.Show, s.opt.Credentials...)
		}
		if prepare != nil {
			if err := prepare(tmp); err != nil {
				return fail(err)
			}
		}
		found, err := findRepos(work)
		if err == nil {
			err = found.ready(work)
		}
		if err != nil {
			return fail(fmt.Errorf("the git repositories here could not be made safe: %w", err))
		}
		j.Repos = found.git
		defer func() { afterGit(work, found, &res, out) }()
		var own *copied
		var began int64
		if req.Copy {
			var err error
			if own, err = s.openCopy(task, work); err != nil {
				return fail(err)
			}
			own.guard = found.guarded()
			time.Sleep(clockTick)
			began = time.Now().Add(-clockTick).UnixNano()
			j.Layer, j.Write = own.dir, nil
			now := time.Now()
			os.Chtimes(own.dir, now, now) // see sweepCopies
			if req.Land {
				release, err := s.claim(ctx, own, work, write)
				if err != nil {
					return fail(err)
				}
				defer release()
				took, both, err := own.takeIn(work, write)
				if err != nil {
					return fail(err)
				}
				if err := s.report(out, own, task, took, both); err != nil {
					return fail(err)
				}
				if len(both) > 0 {
					return result{code: 1}
				}
				time.Sleep(clockTick)
				began = time.Now().Add(-clockTick).UnixNano()
			}
		} else if !core.Within(".", write) || req.Spare != nil {
			j.Layer = s.path(id, ".layer")
			if req.Spare != nil {
				j.Write = nil // looked at before it reaches the workspace, all of it
			}
			defer removeAll(j.Layer)
			for _, d := range []string{"up", "wk"} {
				if err := os.MkdirAll(filepath.Join(j.Layer, d), 0o755); err != nil {
					return fail(err)
				}
			}
		}
		ctx, cancel := context.WithCancel(ctx)
		var full atomic.Bool
		go watchTmp(ctx, tmp, s.opt.Limits.TmpMB<<20, func() { full.Store(true); cancel() })
		rep, code, err := j.run(ctx, out)
		cancel()
		if err != nil {
			return fail(err)
		}
		res = result{code: code, err: rep.Error}
		if full.Load() {
			res.err = fmt.Sprintf("stopped, because this task's /tmp grew past its limit of %d MB", s.opt.Limits.TmpMB)
			stopped = func() bool { return true } // what it wrote is not kept
		}
		if rep.Blocked > 0 {
			res.refused = append(res.refused, "network access; this command has none")
		}
		if rep.Unheard > 0 {
			// Not a breach: it may be a test waiting for its own server. But a worker that
			// is not told takes a running service for a dead one, and says so to a person.
			fmt.Fprint(out, unheard)
		}
		if own != nil {
			if err := s.keepOwn(own, req, work, began, &res, out, stopped); err != nil {
				res.code, res.err = -1, "this task's copy of the files could not be handled: "+err.Error()
			}
			return res
		}
		if j.Layer != "" && !stopped() {
			refused, kept, err := merge(filepath.Join(j.Layer, "up"), work, write, found.guarded(), req.Spare)
			res.refused, res.kept = append(res.refused, refused...), kept
			if err != nil {
				res.err = "the command ran, but its files could not all be saved: " + err.Error()
			}
		}
		return res
	}
}

const unheard = "\nNote: a connection to this machine was refused. That does not show that the service is down: " +
	"this command has no network and reaches only what it started itself. If you have network_shell, use that; a person is asked first.\n"

// afterGit undoes what a call made of git repositories that could run a program, and
// says so; and that not all were looked at, if so.
func afterGit(work string, found repos, res *result, out io.Writer) {
	said, err := disarm(work, found)
	res.refused = append(res.refused, said...)
	if err != nil && res.err == "" {
		res.err = "the git repositories here could not be checked after the command: " + err.Error()
	}
	if found.partial {
		fmt.Fprintf(out, "\nNote: there are too many folders here to look through all of them for git repositories (more than %d, or deeper than %d). "+
			"The hooks and settings of repositories past that were not protected from this command.\n", maxRepoDirs, maxRepoDepth)
	}
}

func (j *jail) run(ctx context.Context, out io.Writer) (rep jailReport, code int, err error) {
	inR, inW, err := os.Pipe()
	if err != nil {
		return rep, 0, err
	}
	repR, repW, err := os.Pipe()
	if err != nil {
		inR.Close()
		inW.Close()
		return rep, 0, err
	}
	defer repR.Close()
	c := j.command()
	c.ExtraFiles = []*os.File{inR, repW}
	c.Stdout, c.Stderr = out, out
	c.WaitDelay = 2 * time.Second
	err = c.Start()
	inR.Close()
	repW.Close()
	if err != nil {
		inW.Close()
		return rep, 0, err
	}
	stop := context.AfterFunc(ctx, func() { endGroup(c) })
	defer stop()
	go func() { json.NewEncoder(inW).Encode(j); inW.Close() }()
	b, _ := io.ReadAll(io.LimitReader(repR, 1<<16)) // ends when the sandbox does
	c.Wait()
	code = c.ProcessState.ExitCode()
	json.Unmarshal(b, &rep)
	if code == 125 && rep.Error != "" {
		return rep, code, errors.New("sandbox: " + rep.Error)
	}
	return rep, code, nil
}

// endGroup ends a command this hand started, and its children. Setpgid made the
// command the leader of its own group, so the group is only ever ours.
func endGroup(c *exec.Cmd) {
	if c.Process != nil && c.Process.Pid > 1 {
		syscall.Kill(-c.Process.Pid, syscall.SIGKILL)
	}
}

// SelfTest runs the test a hand runs at start, in a folder of its own. dir should
// be on the disk the hand's files are on: the overlay depends on it.
func SelfTest(dir string) error {
	state, err := realDir(filepath.Join(dir, "state"), 0o700)
	if err != nil {
		return err
	}
	work, err := realDir(filepath.Join(dir, "work"), 0o755)
	if err != nil {
		return err
	}
	for _, d := range []string{"calls", "tmp", "root"} {
		if err := os.MkdirAll(filepath.Join(state, d), 0o700); err != nil {
			return err
		}
	}
	// What the test makes sure a command cannot see.
	if err := os.WriteFile(filepath.Join(state, "ledger-id"), []byte("self-test"), 0o600); err != nil {
		return err
	}
	s := &Server{state: state, work: work, calls: map[string]*live{}, opt: Options{Limits: DefaultLimits}}
	return s.selfTest()
}

// share puts a long output where the task's later commands can read it.
func (s *Server) share(id, task string) {
	fi, err := os.Stat(s.path(id, ".out"))
	if err != nil || task == "" || fi.Size() <= core.InlineOutput {
		return
	}
	in, err := os.Open(s.path(id, ".out"))
	if err != nil {
		return
	}
	defer in.Close()
	if err := s.give(task, strings.TrimPrefix(core.OutputPath(id), "/tmp/"), in); err != nil {
		fmt.Fprintf(os.Stderr, "hand: the task cannot read the full output of %s: %v\n", id, err)
	}
}

// sweep removes what a crash or a long-finished task left behind.
func (s *Server) sweep() {
	s.sweepCopies()
	s.sweepGiven()
	removeAll(filepath.Join(s.state, "browsers")) // the old throwaway profiles
	if socks, _ := filepath.Glob(filepath.Join(s.state, "browser-profiles", "*", relaySock)); socks != nil {
		for _, sock := range socks {
			os.Remove(sock) // a crash left it; the profile itself persists
		}
	}
	layers, _ := filepath.Glob(filepath.Join(s.state, "calls", "*.layer"))
	for _, l := range layers {
		removeAll(l)
	}
	tmps, _ := filepath.Glob(filepath.Join(s.state, "tmp", "*"))
	for _, t := range tmps {
		if fi, err := os.Stat(t); err == nil && time.Since(fi.ModTime()) > keepTmp {
			removeAll(t)
		}
	}
}

// program runs one of the hand's own tools: a fixed command, with the input on
// stdin so that nothing a model wrote is ever parsed as a command line.
func (s *Server) program(id, work string, t core.Tool, input json.RawMessage) runner {
	return func(ctx context.Context, out io.Writer, _ func() bool) result {
		c := exec.Command(t.Command[0], t.Command[1:]...)
		c.Dir = work
		c.Env = append(os.Environ(), "ZMORA_CALL_ID="+id)
		c.Stdin = bytes.NewReader(input)
		c.Stdout, c.Stderr = out, out
		c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
		c.WaitDelay = 2 * time.Second
		if err := c.Start(); err != nil {
			return result{code: -1, err: "nothing was run: " + err.Error()}
		}
		stop := context.AfterFunc(ctx, func() { endGroup(c) })
		defer stop()
		err := c.Wait()
		res := result{code: c.ProcessState.ExitCode()}
		if err != nil {
			res.err = err.Error()
		}
		return res
	}
}

var (
	dropRE  = regexp.MustCompile(`(?is)<(script|style|noscript|svg|head)\b.*?</(script|style|noscript|svg|head)>|<!--.*?-->`)
	blockRE = regexp.MustCompile(`(?i)<(/p|/div|/li|/tr|/h[1-6]|br)\b[^>]*>`)
	titleRE = regexp.MustCompile(`(?is)<title\b[^>]*>(.*?)</title>`)
	tagRE   = regexp.MustCompile(`<[^>]*>`)
	spaceRE = regexp.MustCompile(`[ \t\r\f\v]+`)
	blankRE = regexp.MustCompile(`\n\s*\n+`)
)

// publicOnly refuses the machine itself and the local network, where a mere GET
// can switch things. It sees the resolved address, so a name cannot hide one.
func publicOnly(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return err
	}
	if !public(ap.Addr()) {
		// No address in the error: it reaches the model, and what a name
		// resolves to inside the network is not the model's to learn.
		return errors.New("that address is not on the public internet")
	}
	return nil
}

// notPublic holds ranges a router may still pass on. The IPv6 ones carry an IPv4
// address, which a translator on the way could turn into one on the local network.
var notPublic = func() (out []netip.Prefix) {
	for _, p := range []string{"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "198.18.0.0/15", "240.0.0.0/4",
		"::/96", "64:ff9b::/96", "64:ff9b:1::/48", "2002::/16", "2001::/32", "100::/64", "fec0::/10"} {
		out = append(out, netip.MustParsePrefix(p))
	}
	return out
}()

func public(a netip.Addr) bool {
	a = a.Unmap()
	if !a.IsGlobalUnicast() || a.IsPrivate() {
		return false
	}
	for _, p := range notPublic {
		if p.Contains(a) {
			return false
		}
	}
	// ISATAP puts an IPv4 address after 0000:5efe or 0200:5efe, under any prefix.
	if b := a.As16(); a.Is6() && b[9] == 0 && b[10] == 0x5e && b[11] == 0xfe && (b[8] == 0 || b[8] == 2) {
		return public(netip.AddrFrom4([4]byte(b[12:])))
	}
	return true
}

// pageText is what a page says, its title first.
func pageText(page string) string {
	title := titleRE.FindStringSubmatch(page)
	text := blockRE.ReplaceAllString(dropRE.ReplaceAllString(page, ""), "\n")
	text = html.UnescapeString(tagRE.ReplaceAllString(text, ""))
	text = strings.TrimSpace(blankRE.ReplaceAllString(spaceRE.ReplaceAllString(text, " "), "\n\n"))
	if title != nil {
		text = "Title: " + strings.Join(strings.Fields(html.UnescapeString(title[1])), " ") + "\n\n" + text
	}
	return text
}

// webError is a fetch failure in words that carry no network internals:
// a DNS error names the resolver, a dial error the resolved address, and
// either would tell a sandboxed task about the local network it may not
// reach. The address the model itself asked for is its own; what the name
// resolved to is not.
func webError(err error) string {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	var dns *net.DNSError
	switch {
	case errors.As(err, &dns):
		return "that name could not be looked up"
	case strings.Contains(err.Error(), "not on the public internet"):
		return "that address is not on the public internet"
	}
	var op *net.OpError
	if errors.As(err, &op) {
		return "that address could not be reached"
	}
	return err.Error()
}

func webGet(u string, trusted bool) runner {
	return func(ctx context.Context, out io.Writer, _ func() bool) result {
		fail := func(err error) result { return result{code: 1, err: webError(err)} }
		// Trusted may fetch this machine and the local network; sandboxed is
		// public addresses only, redirects included (the dialer checks each).
		d := &net.Dialer{Timeout: 10 * time.Second}
		if !trusted {
			d.Control = publicOnly
		}
		client := &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{DialContext: d.DialContext, DisableKeepAlives: true}}
		req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
		if err != nil {
			return fail(err)
		}
		req.Header.Set("User-Agent", "zmora/2")
		resp, err := client.Do(req)
		if err != nil {
			return fail(err)
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		if err != nil {
			return fail(err)
		}
		text := string(b)
		if strings.Contains(resp.Header.Get("Content-Type"), "html") {
			text = pageText(text)
		}
		fmt.Fprintf(out, "HTTP %s, %s\n\n%s\n", resp.Status, resp.Header.Get("Content-Type"), text)
		if resp.StatusCode >= 400 {
			return result{code: 1}
		}
		return result{}
	}
}
