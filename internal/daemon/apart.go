package daemon

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"zmora/internal/core"
	"zmora/internal/hand"
	"zmora/internal/model"
)

// peopleDir is the part of the workspace the others have their folders in.
const peopleDir = "people"

// Apart refuses a work folder that holds something a task must never reach: what
// decides about tasks (settings, keys, the log, skills) or an account sign-in.
func Apart(work, data, skills string, c model.Config) error {
	w := RealPath(work)
	for _, x := range []struct{ what, dir string }{{"the data folder", data}, {"the skills folder", skills}} {
		if d := RealPath(x.dir); core.Within(w, []string{d}) || core.Within(d, []string{w}) {
			return fmt.Errorf("%s (%s) and the work folder (%s) must be apart, or a task could change what it is allowed to do", x.what, x.dir, work)
		}
	}
	home, _ := os.UserHomeDir()
	for _, p := range c.Providers {
		dir := p.LoginDir
		if p.Kind != "claude-code" {
			continue
		} else if dir == "" {
			dir = filepath.Join(home, ".claude") // where Claude Code keeps its own
		}
		if d := RealPath(dir); core.Within(d, []string{w}) || core.Within(w, []string{d}) {
			return fmt.Errorf("the sign-in of %s (%s) is inside the work folder (%s), where every task could read it. Use another work folder", p.Name, dir, work)
		}
	}
	return nil
}

// exposed is Apart for the hand in use. The paths of another machine are not ours.
func (e *Engine) exposed(h *hand.Client, work string) error {
	if !h.Local() {
		return nil
	}
	return Apart(work, e.cfg.DataDir, e.skillsDir(), e.cfg.Settings.Config())
}

// keepOut hides the folders of the others from an owner's task, whose workspace is
// all of it. Only a brief that names one of them reaches it.
func (e *Engine) keepOut(t core.Task, req *hand.Request) {
	if t.Spec.Folder != "" || len(e.cfg.Settings.Config().People) < 2 {
		return // it sees nothing but its own, or there is nobody else
	}
	req.Hide = peopleDir
	for _, p := range append(append([]string{}, t.Spec.Scope...), t.Spec.Output) {
		if p = path.Clean(p); p == peopleDir {
			req.Hide = "" // all of them, by name
			return
		}
		if who := ofOthers(p); who != "" {
			req.Keep = append(req.Keep, who)
		}
	}
}

// ofOthers is the person's folder a path is in, or "".
func ofOthers(p string) string {
	parts := strings.SplitN(path.Clean(p), "/", 3)
	if len(parts) < 2 || parts[0] != peopleDir {
		return ""
	}
	return peopleDir + "/" + parts[1]
}

// reachesOthers lists what a brief asks for in folders of others that its parent
// was not given by name. Being allowed "." does not cover them.
func reachesOthers(sp, parent core.Spec) (bad []string) {
	named := []string{}
	for _, p := range append(append([]string{}, parent.Scope...), parent.Output) {
		if p = path.Clean(p); p == peopleDir || ofOthers(p) != "" {
			named = append(named, p)
		}
	}
	for _, p := range append(append([]string{}, sp.Scope...), sp.Output) {
		if p = path.Clean(p); (p == peopleDir || ofOthers(p) != "") && !core.Within(p, named) {
			bad = append(bad, "scope: "+p+" belongs to another person and your own brief does not name it")
		}
	}
	return bad
}
