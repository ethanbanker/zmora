package model

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// A sign-in to a Claude subscription is done by Claude Code itself: it shows a
// link, the person signs in on any device and pastes the code Anthropic shows,
// and Claude Code keeps the credentials in its own folder. Zmora only passes the
// link and the code along; it never sees or stores what Claude Code keeps.

// ClaudePath finds Claude Code: where it is set to be, or on the path, or where
// its own installer puts it, which a service's path often leaves out.
func ClaudePath(bin string) (string, error) {
	if p, err := exec.LookPath(cmp.Or(bin, "claude")); err == nil || bin != "" {
		return p, err
	}
	home, _ := os.UserHomeDir()
	return exec.LookPath(filepath.Join(home, ".local", "bin", "claude"))
}

// claudeBin is the program to run for bin.
func claudeBin(bin string) string {
	if p, err := ClaudePath(bin); err == nil {
		return p
	}
	return cmp.Or(bin, "claude")
}

// OwnSignInDir reports whether dir is a sign-in folder Zmora made for one
// provider alone: the usual Claude Code folder's name plus the random
// suffix beginSignIn gives it (~/.claude-<12 hex>). Anything else — the
// usual folder itself, or a folder found on the machine and adopted —
// may be shared with another program (a second harness, Claude Code run
// by hand): when such a sign-in is renewed, the refresh can invalidate
// the other copy, and the fallback dies silently. The name is the only
// evidence available without reading credentials, which Zmora never
// does, so the wording everywhere is "may be shared".
func OwnSignInDir(dir string) bool {
	base := filepath.Base(filepath.Clean(dir))
	suffix, ok := strings.CutPrefix(base, ".claude-")
	if !ok || len(suffix) != 12 {
		return false
	}
	for _, c := range suffix {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// SharedSignIn reports whether this provider's sign-in may be shared
// with another program: a Claude Code provider whose folder Zmora did
// not make for it alone. Signing in again in Zmora moves it to a folder
// of its own (see endSignIn) and leaves the other copy untouched.
func (p Provider) SharedSignIn() bool {
	k, _ := KindOf(p.Kind)
	return k.Speaks == speakClaudeCode && !OwnSignInDir(p.LoginDir)
}

// Login is one sign-in under way.
type Login struct {
	URL  string
	Dir  string
	cmd  *exec.Cmd
	tty  *os.File
	mu   sync.Mutex
	out  bytes.Buffer
	done chan struct{}
	err  error
}

// LoginWait is how long Claude Code is given to show its link, and then to take
// the code.
var LoginWait = 30 * time.Second

// StartLogin has Claude Code begin a subscription sign-in kept in dir, and returns
// once it shows the link to open.
func StartLogin(bin, dir string) (*Login, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	tty, pts, err := openPTY()
	if err != nil {
		return nil, fmt.Errorf("cannot start the sign-in: %v", err)
	}
	defer pts.Close()
	c := exec.Command(claudeBin(bin), "auth", "login", "--claudeai")
	// A browser is never opened here: the person opens the link wherever they are.
	c.Env = claudeEnv(dir, "BROWSER=/bin/false", "TERM=dumb", "NO_COLOR=1")
	c.Dir = elsewhere()
	c.Stdin, c.Stdout, c.Stderr = pts, pts, pts
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	if err := c.Start(); err != nil {
		tty.Close()
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
			return nil, errors.New("Claude Code is not installed on this machine")
		}
		return nil, fmt.Errorf("cannot start Claude Code: %v", err)
	}
	l := &Login{Dir: dir, cmd: c, tty: tty, done: make(chan struct{})}
	go l.read()
	go func() { l.err = c.Wait(); close(l.done) }()
	deadline := time.After(LoginWait)
	for {
		if u := loginURL(l.said()); u != "" {
			l.URL = u
			return l, nil
		}
		select {
		case <-l.done:
			l.Close()
			return nil, fmt.Errorf("Claude Code stopped before it showed a sign-in link: %s", lastLine(l.said()))
		case <-deadline:
			l.Close()
			return nil, errors.New("Claude Code did not show a sign-in link in time")
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func (l *Login) read() {
	buf := make([]byte, 4096)
	for {
		n, err := l.tty.Read(buf)
		l.mu.Lock()
		if l.out.Len() < 1<<20 {
			l.out.Write(buf[:n])
		}
		l.mu.Unlock()
		if err != nil {
			return
		}
	}
}

func (l *Login) said() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.out.String()
}

// Finish gives Claude Code the code from the sign-in page and waits for it to
// finish, then asks it who is signed in. The code is passed on as it is typed and
// kept nowhere.
func (l *Login) Finish(ctx context.Context, bin, code string) (SignIn, error) {
	code = strings.TrimSpace(code)
	if code == "" || strings.ContainsAny(code, "\r\n\x00\x1b") || len(code) > 4096 {
		return SignIn{}, errors.New("paste the code the sign-in page shows")
	}
	l.mu.Lock()
	before := l.out.Len()
	l.mu.Unlock()
	if _, err := l.tty.WriteString(code + "\r"); err != nil {
		return SignIn{}, errors.New("the sign-in ended; start it again")
	}
	select {
	case <-l.done:
	case <-time.After(LoginWait * 2):
		l.Close()
		return SignIn{}, errors.New("Claude Code did not finish the sign-in in time; start it again")
	case <-ctx.Done():
		l.Close()
		return SignIn{}, ctx.Err()
	}
	who, err := WhoIs(ctx, bin, l.Dir)
	if err != nil {
		after := l.said()
		if before < len(after) {
			after = after[before:]
		}
		if why := lastLine(after); why != "" {
			return SignIn{}, fmt.Errorf("the sign-in did not work: %s", why)
		}
		return SignIn{}, fmt.Errorf("the sign-in did not work: %v", err)
	}
	return who, nil
}

// Close ends a sign-in that is not finished.
func (l *Login) Close() {
	if l.cmd.Process != nil {
		syscall.Kill(-l.cmd.Process.Pid, syscall.SIGKILL)
	}
	l.tty.Close()
}

// Ended reports a sign-in whose Claude Code has stopped.
func (l *Login) Ended() bool {
	select {
	case <-l.done:
		return true
	default:
		return false
	}
}

var (
	escapes   = regexp.MustCompile(`\x1b\][^\x07\x1b]*(\x07|\x1b\\)|\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b[@-_]`)
	hyperlink = regexp.MustCompile(`\x1b\]8;[^;\x07\x1b]*;(https://[^\x07\x1b\s]+)(\x07|\x1b\\)`)
	loginLink = regexp.MustCompile(`https://(claude\.ai|claude\.com|console\.anthropic\.com|platform\.claude\.com)/[^\s\x07\x1b"'<>]*oauth[^\s\x07\x1b"'<>]*`)
)

// loginURL is the sign-in link in what Claude Code printed: the target of a
// terminal hyperlink if it made one, which is never cut short by the width of the
// terminal, or else the link as printed.
func loginURL(out string) string {
	for _, m := range hyperlink.FindAllStringSubmatch(out, -1) {
		if loginLink.MatchString(m[1]) {
			return m[1]
		}
	}
	return loginLink.FindString(escapes.ReplaceAllString(out, ""))
}

// lastLine is the last thing Claude Code printed, as plain words.
func lastLine(out string) string {
	lines := strings.FieldsFunc(escapes.ReplaceAllString(out, ""), func(r rune) bool { return r == '\n' || r == '\r' })
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); l != "" && !strings.HasPrefix(l, "Paste code") {
			return plainText(l, 200)
		}
	}
	return ""
}

// openPTY opens a pseudo-terminal: Claude Code asks for the code only on one.
func openPTY() (tty, pts *os.File, err error) {
	tty, err = os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, err
	}
	fd := int(tty.Fd())
	if err = unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err == nil {
		var n int
		if n, err = unix.IoctlGetInt(fd, unix.TIOCGPTN); err == nil {
			// Wide, so that a link is printed on one line.
			unix.IoctlSetWinsize(fd, unix.TIOCSWINSZ, &unix.Winsize{Row: 50, Col: 1000})
			pts, err = os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|syscall.O_NOCTTY, 0)
		}
	}
	if err != nil {
		tty.Close()
		return nil, nil, err
	}
	return tty, pts, nil
}
