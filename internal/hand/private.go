package hand

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"zmora/internal/core"
)

type open struct{ dir, why string }

// readable are the folders some command can read: all of them, or those of
// network commands a person approved.
func readable(o Options, work string) []open {
	var all []open
	for _, p := range system {
		all = append(all, open{p, "a system folder every command can read"})
	}
	for _, p := range o.Show {
		all = append(all, open{p, "shown to every command (--show)"})
	}
	for _, p := range o.Credentials {
		all = append(all, open{p, "readable by approved network commands (--credentials)"})
	}
	return append(all, open{work, "the workspace"})
}

// seen lists the folders some command of this hand can read, for Hello.
func (s *Server) seen() []string {
	var out []string
	for _, x := range readable(s.opt, s.work) {
		out = append(out, x.dir)
	}
	return out
}

// unseen refuses a private path that some command could read anyway.
func unseen(o Options, work string) error {
	all := readable(o, work)
	for _, p := range o.Private {
		if !filepath.IsAbs(p) {
			return fmt.Errorf("private path %s: use an absolute path", p)
		}
		mine := resolved(p)
		for _, x := range all {
			for _, d := range []string{filepath.Clean(x.dir), resolved(x.dir)} {
				if core.Within(mine, []string{d}) {
					return fmt.Errorf("%s has to stay out of reach of commands, but it is inside %s, which is %s. Move it, or take %s out", p, x.dir, x.why, x.dir)
				}
			}
		}
	}
	return nil
}

// resolved is a path with its links resolved, as far as it exists.
func resolved(p string) string {
	p = filepath.Clean(p)
	rest := ""
	for {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			return filepath.Join(r, rest)
		}
		parent := filepath.Dir(p)
		if parent == p {
			return filepath.Join(p, rest)
		}
		rest, p = filepath.Join(filepath.Base(p), rest), parent
	}
}

// selfTest proves the properties the rest of the harness relies on: commands
// cannot write to the system, and cannot see the ledger or a private path.
func (s *Server) selfTest() error {
	hidden := append([]string{filepath.Join(s.state, "ledger-id")}, s.opt.Private...)
	var cmd strings.Builder
	cmd.WriteString("echo x 2>/dev/null > /usr/.zmora-probe; test ! -e /usr/.zmora-probe || exit 1\n")
	for _, p := range hidden {
		fmt.Fprintf(&cmd, "if test -e %s; then echo 'visible: '%s; exit 1; fi\n", quote(p), quote(p))
	}
	cmd.WriteString("test -d . && echo sealed")
	var out strings.Builder
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	res := s.sandboxed("selftest", s.work, Request{}, nil, cmd.String(), false)(ctx, &out, func() bool { return true })
	if res.err != "" {
		return errors.New(explain(res.err, thisHost()))
	}
	if !strings.Contains(out.String(), "sealed\n") {
		return fmt.Errorf("self-test failed (exit %d): %s", res.code, out.String())
	}
	return nil
}

// quote makes a word for the shell that is taken as it is.
func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
