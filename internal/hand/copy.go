package hand

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"

	"zmora/internal/core"
)

// A task can have its own copy of the workspace. The copy is an overlay that stays
// from call to call: the task sees the real files plus its own changes, and nobody
// else sees those. They reach the workspace in one go, when the last check passes.
//
// Files the task did not touch are the real ones, so it does see others change them.
// What it did touch is compared before the last check: if somebody else changed that
// too, their edits are merged into the copy, so that the check sees both. Where both
// changed the same lines nothing is kept, and the task is shown those places.

const (
	keepCopy = 30 * 24 * time.Hour // after its last call
	// The clock behind file times is up to one tick behind the one we can read.
	clockTick = 10 * time.Millisecond
	maxTheirs = 20  // files shown per conflict
	maxPlace  = 600 // characters shown of one side of a place both changed
)

type copied struct {
	dir   string
	guard []string         // of this call: see merger
	Born  int64            `json:"born"` // unix ns, before its first call
	Work  string           `json:"work"`
	Seen  map[string]touch `json:"seen"`
}

// touch is what the real file was like when the task first changed its copy, or when
// it was last told that somebody else had changed it.
type touch struct {
	At     int64 `json:"at"` // unix ns
	Exists bool  `json:"exists"`
	Told   bool  `json:"told,omitempty"`
}

func (s *Server) openCopy(task, work string) (*copied, error) {
	if task == "" {
		return nil, errors.New("only a task can have its own copy")
	}
	c := &copied{dir: filepath.Join(s.state, "copies", task), Seen: map[string]touch{}}
	if _, err := os.Stat(filepath.Join(c.dir, "gone")); err == nil {
		return nil, fmt.Errorf("this task's copy of the files was cleared after %d days without use; make a new task", int(keepCopy.Hours()/24))
	}
	for _, d := range []string{"up", "wk"} {
		if err := os.MkdirAll(filepath.Join(c.dir, d), 0o755); err != nil {
			return nil, err
		}
	}
	b, err := os.ReadFile(filepath.Join(c.dir, "seen"))
	if errors.Is(err, os.ErrNotExist) {
		time.Sleep(clockTick)
		c.Born, c.Work = time.Now().Add(-clockTick).UnixNano(), work
		return c, c.save()
	} else if err != nil {
		return nil, err
	}
	return c, json.Unmarshal(b, c)
}

func (c *copied) save() error {
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return writeDurable(filepath.Join(c.dir, "seen"), b)
}

// open is a merger from the copy to the workspace, and what closes it.
func (c *copied) open(work string, write []string) (*merger, func(), error) {
	from, err := os.OpenRoot(filepath.Join(c.dir, "up"))
	if err != nil {
		return nil, nil, err
	}
	to, err := os.OpenRoot(work)
	if err != nil {
		from.Close()
		return nil, nil, err
	}
	return &merger{from: from, to: to, upper: from.Name(), write: write, guard: c.guard}, func() { from.Close(); to.Close() }, nil
}

// after a call: undo what is out of scope, and note when the rest was first touched.
func (c *copied) after(work string, write []string, began int64, spare *Spare) (refused, kept []string, err error) {
	m, done, err := c.open(work, write)
	if err != nil {
		return nil, nil, err
	}
	defer done()
	m.spare = spare
	if err := m.prune("."); err != nil {
		return nil, nil, err
	}
	if err := m.giveBack(); err != nil {
		return nil, nil, err
	}
	err = m.changes(".", func(rel string, _ os.FileInfo) error {
		if _, ok := c.Seen[rel]; !ok {
			at, e := c.remember(m, rel, began)
			if e != nil {
				return e
			}
			_, e = m.to.Lstat(rel)
			c.Seen[rel] = touch{At: at, Exists: e == nil}
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return m.list(), m.kept, c.save()
}

// remember keeps the real file as it was when the task first changed its copy, which
// is what tells their edits from its own. It returns since when a change by others
// is one the task may not know of.
//
// A task can read a file, and write all of it again from memory a few calls later.
// If somebody changed it in between, that would look like the task had removed their
// edits. So an older version kept by outdate counts, and if the file changed since the
// task began and there is none, the clash is for the task.
func (c *copied) remember(m *merger, rel string, began int64) (int64, error) {
	if c.known(rel) != nil {
		return 0, nil
	}
	b, fi := text(m.to, rel)
	if b == nil {
		return c.Born, nil
	}
	if changeTime(fi) >= c.Born {
		return c.Born, nil
	}
	if now, err := m.to.Lstat(rel); err != nil || changeTime(now) != changeTime(fi) {
		return c.Born, nil
	}
	return began, c.base(rel, b)
}

// outdate hands the versions about to be replaced to the other copies in use that
// have not changed those files yet. Needs landing.
func (s *Server) outdate(c *copied, m *merger, rels []string) error {
	dirs, _ := filepath.Glob(filepath.Join(s.state, "copies", "*"))
	for _, d := range dirs {
		if fi, err := os.Stat(d); d == c.dir || err != nil || time.Since(fi.ModTime()) > 24*time.Hour {
			continue // one that old is told about the clash instead
		}
		o := &copied{dir: d}
		if b, err := os.ReadFile(filepath.Join(d, "seen")); err != nil || json.Unmarshal(b, o) != nil || o.Work != c.Work {
			continue
		}
		for _, rel := range rels {
			if _, changed := o.Seen[rel]; changed || o.known(rel) != nil {
				continue
			}
			if b, fi := text(m.to, rel); b != nil && changeTime(fi) < o.Born {
				if err := o.base(rel, b); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// base sets what counts as the version the task started from. The very first one is
// kept as well, because a task may write that again from memory at any time.
func (c *copied) base(rel string, b []byte) error {
	if was := c.known(rel); was != nil && c.version("first", rel) == nil {
		if err := c.keep("first", rel, was); err != nil {
			return err
		}
	}
	return c.keep("base", rel, b)
}

func (c *copied) keep(dir, rel string, b []byte) error {
	if err := os.MkdirAll(filepath.Join(c.dir, dir), 0o700); err != nil {
		return err
	}
	root, err := os.OpenRoot(filepath.Join(c.dir, dir))
	if err != nil {
		return err
	}
	defer root.Close()
	if err := root.MkdirAll(path.Dir(rel), 0o700); err != nil {
		return err
	}
	return replace(root, rel, b, 0o600)
}

func (c *copied) known(rel string) []byte { return c.version("base", rel) }

func (c *copied) version(dir, rel string) []byte {
	root, err := os.OpenRoot(filepath.Join(c.dir, dir))
	if err != nil {
		return nil
	}
	defer root.Close()
	b, _ := text(root, rel)
	return b
}

// text is a plain file that can be merged by lines, or nil. An empty one is not nil.
func text(r *os.Root, rel string) ([]byte, os.FileInfo) {
	if fi, err := r.Lstat(rel); err != nil || !fi.Mode().IsRegular() || fi.Size() > maxMerge {
		return nil, nil
	}
	f, err := r.Open(rel)
	if err != nil {
		return nil, nil
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, nil
	}
	b, err := io.ReadAll(io.LimitReader(f, maxMerge+1))
	if err != nil || !isText(b) {
		return nil, nil
	}
	return append([]byte{}, b...), fi
}

// replace writes a file in one step.
func replace(r *os.Root, rel string, b []byte, mode os.FileMode) error {
	tmp := path.Join(path.Dir(rel), ".zmora.tmp")
	r.Remove(tmp)
	f, err := r.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	err = errors.Join(err, f.Chmod(mode), f.Close())
	if err == nil {
		err = r.Rename(tmp, rel)
	}
	if err != nil {
		r.Remove(tmp)
	}
	return err
}

// takeIn merges what others changed meanwhile into the copy, before the last check
// runs on it. It returns the files, and for a file with places both changed, those.
// A crash in between is no matter: merging the same change twice gives the same.
func (c *copied) takeIn(work string, write []string) (took []string, both map[string][]overlap, err error) {
	m, done, err := c.open(work, write)
	if err != nil {
		return nil, nil, err
	}
	defer done()
	clash, err := c.clashes(m)
	if err != nil {
		return nil, nil, err
	}
	var rels []string
	if err := m.changes(".", func(rel string, _ os.FileInfo) error { rels = append(rels, rel); return nil }); err != nil {
		return nil, nil, err
	}
	sort.Strings(rels)
	both = map[string][]overlap{}
	for _, rel := range rels {
		first, clashed := c.version("first", rel), slices.Contains(clash, rel)
		if first == nil && !clashed {
			continue
		}
		time.Sleep(clockTick)
		now := time.Now().Add(-clockTick).UnixNano()
		base := c.known(rel)
		mine, fi := text(m.from, rel)
		theirs, _ := text(m.to, rel)
		if base == nil || mine == nil || theirs == nil || (c.Seen[rel].Told && changeTime(fi) < c.Seen[rel].At) {
			continue
		}
		out, places := string(mine), []overlap(nil)
		if first != nil {
			// It had their edits, up to base. What is back to how it was at first was
			// written from memory, so their edits go in again.
			var all []overlap
			out, all = merge3(first, mine, base)
			for _, o := range all {
				if o.undone() {
					places = append(places, o)
				}
			}
		}
		out, more := merge3(base, []byte(out), theirs)
		places = append(places, more...)
		if !clashed && len(places) == 0 && out == string(mine) {
			continue
		}
		if err := replace(m.from, rel, []byte(out), fi.Mode().Perm()); err != nil {
			return nil, nil, err
		}
		if len(places) > 0 {
			both[rel] = places
			time.Sleep(clockTick)
			now = time.Now().Add(-clockTick / 2).UnixNano() // it has to write the file again after this
		}
		// In this order: with their version as the base, but the clash not noted, a
		// crash would let mine win unseen.
		c.Seen[rel] = touch{At: now, Exists: true, Told: len(places) > 0}
		if err := errors.Join(c.save(), c.base(rel, theirs)); err != nil {
			return nil, nil, err
		}
		took = append(took, rel)
	}
	return took, both, nil
}

// claim waits until no other task that changed the same files is between merging and
// landing, so that nobody's check is outdated by the time it has passed.
func (s *Server) claim(ctx context.Context, c *copied, work string, write []string) (release func(), err error) {
	m, done, err := c.open(work, write)
	if err != nil {
		return nil, err
	}
	defer done()
	var mine []string
	if err := m.changes(".", func(rel string, _ os.FileInfo) error { mine = append(mine, filepath.Join(work, rel)); return nil }); err != nil {
		return nil, err
	}
	free := func() bool {
		s.landing.Lock()
		defer s.landing.Unlock()
		for _, theirs := range s.claims {
			for _, a := range theirs {
				for _, b := range mine {
					if core.Within(a, []string{b}) || core.Within(b, []string{a}) {
						return false
					}
				}
			}
		}
		if s.claims == nil {
			s.claims = map[*copied][]string{}
		}
		s.claims[c] = mine
		return true
	}
	for !free() {
		select {
		case <-ctx.Done():
			return nil, errors.New("other tasks that changed the same files are still being checked")
		case <-time.After(20 * time.Millisecond):
		}
	}
	return func() { s.landing.Lock(); delete(s.claims, c); s.landing.Unlock() }, nil
}

// report says what takeIn did.
func (s *Server) report(out io.Writer, c *copied, task string, took []string, both map[string][]overlap) error {
	if len(took) > 0 {
		fmt.Fprintf(out, "Others changed these files while you worked. Their edits are now in your copy too: %s\n", listed(took))
	}
	if len(both) == 0 {
		return nil
	}
	fmt.Fprint(out, "\nNothing was kept yet, because both of you changed the same lines. Your version of them is in the file:\n")
	n := 0
	for _, rel := range took {
		if len(both[rel]) == 0 {
			continue
		}
		// takeIn made their version the base.
		if err := s.give(task, "theirs/"+rel, bytes.NewReader(c.known(rel))); err != nil {
			return err
		}
		for _, o := range both[rel] {
			if n++; n > maxTheirs {
				break
			}
			fmt.Fprintf(out, "\n%s, yours:\n%s\n%s, theirs:\n%s\n", rel, part(o.mine), rel, part(o.theirs))
		}
		fmt.Fprintf(out, "\nAll of their version of %s is in /tmp/theirs/%s\n", rel, rel)
	}
	fmt.Fprint(out, "\nChange those lines so that the file holds what each of you meant, and leave the rest as it is. Then finish again.\n")
	return nil
}

func part(s string) string {
	if s = strings.TrimRight(s, "\n"); s == "" {
		return "(removed)"
	}
	if len(s) > maxPlace {
		s = strings.ToValidUTF8(s[:maxPlace], "") + "..."
	}
	return s
}

// prune removes what is out of scope from the copy. The workspace stays as it is.
func (m *merger) prune(dir string) error {
	entries, err := fs.ReadDir(m.from.FS(), dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		rel := path.Join(dir, e.Name())
		if m.allowed(rel) {
			continue
		}
		fi, err := m.from.Lstat(rel)
		if err != nil {
			return err
		}
		old, err := m.to.Lstat(rel)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		exists, leads := err == nil, false // to something in scope
		for _, w := range m.write {
			leads = leads || core.Within(w, []string{rel})
		}
		if fi.IsDir() && ((exists && old.IsDir() && !m.opaque(rel)) || (!exists && leads)) {
			if err := m.prune(rel); err != nil {
				return err
			}
			continue
		}
		switch {
		case deleted(fi) && exists:
			m.refuse("delete", rel)
		case !deleted(fi) && !(exists && m.same(rel, fi, old)):
			m.refuse("write", rel)
		}
		if err := m.from.RemoveAll(rel); err != nil {
			return err
		}
	}
	return nil
}

// changes visits every file, link and removed path in the copy.
func (m *merger) changes(rel string, visit func(string, os.FileInfo) error) error {
	entries, err := fs.ReadDir(m.from.FS(), rel)
	if err != nil {
		return err
	}
	for _, e := range entries {
		p := path.Join(rel, e.Name())
		fi, err := m.from.Lstat(p)
		if err != nil {
			return err
		}
		if fi.IsDir() && !m.opaque(p) {
			err = m.changes(p, visit)
		} else {
			err = visit(p, fi)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// touched reports whether anything at or below rel changed at or after a time.
func touched(r *os.Root, rel string, since int64) (bool, error) {
	yes := false
	err := fs.WalkDir(r.FS(), rel, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		if changeTime(fi) >= since {
			yes = true
			return fs.SkipAll
		}
		return nil
	})
	return yes, err
}

func changeTime(fi os.FileInfo) int64 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return st.Ctim.Nano()
	}
	return fi.ModTime().UnixNano()
}

// clashes lists what both this task and somebody else changed. A clash the task was
// told about counts as settled once it has changed its own version again.
func (c *copied) clashes(m *merger) (out []string, err error) {
	err = m.changes(".", func(rel string, fi os.FileInfo) error {
		old, e := m.to.Lstat(rel)
		if e != nil && !errors.Is(e, os.ErrNotExist) {
			return e
		}
		exists, was := e == nil, c.Seen[rel]
		if (!exists && deleted(fi)) || (exists && !deleted(fi) && !fi.IsDir() && m.same(rel, fi, old)) {
			return nil // both did the same
		}
		clash := was.Exists && !exists
		if exists {
			if clash, e = touched(m.to, rel, was.At); e != nil {
				return e
			}
		}
		if clash || (was.Told && changeTime(fi) < was.At) {
			out = append(out, rel)
		}
		return nil
	})
	sort.Strings(out)
	return out, err
}

// keepOwn deals with the copy after a command: what was out of scope is undone, and
// if this was the last check and it passed, the rest goes to the workspace.
func (s *Server) keepOwn(c *copied, req Request, work string, began int64, res *result, out io.Writer, stopped func() bool) error {
	s.landing.Lock() // see outdate
	refused, kept, err := c.after(work, req.Write, began, req.Spare)
	s.landing.Unlock()
	if err != nil {
		return err
	}
	res.refused, res.kept = append(res.refused, refused...), kept
	if !req.Land || res.code != 0 || res.err != "" || stopped() {
		return nil
	}
	busy, err := c.busy(work, req)
	if err != nil {
		return err
	}
	if len(busy) > 0 {
		// The other task writes the real file. If ours went in now, it could write its
		// own version over ours and never know.
		fmt.Fprintf(out, "\nNothing was kept yet. You changed a file that another task is writing right now: %s\nWait a little (sleep 60), then finish again.\n", listed(busy))
		res.code = 1
		return nil
	}
	said, in, err := s.land(c, req.Task, work, req.Write)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "\n%s\n", said)
	res.landed = in
	if !in {
		res.code = 1
	}
	return nil
}

// busy lists what the copy changed that another task is writing just now.
func (c *copied) busy(work string, req Request) (out []string, err error) {
	if len(req.Busy) == 0 {
		return nil, nil
	}
	m, done, err := c.open(work, req.Write)
	if err != nil {
		return nil, err
	}
	defer done()
	err = m.changes(".", func(rel string, _ os.FileInfo) error {
		if core.Within(rel, req.Busy) {
			out = append(out, rel)
		}
		return nil
	})
	return out, err
}

// land brings the copy into the workspace, all of it or nothing. It returns what to
// tell the task, and whether the changes are in.
func (s *Server) land(c *copied, task, work string, write []string) (string, bool, error) {
	s.landing.Lock()
	defer s.landing.Unlock()
	m, done, err := c.open(work, write)
	if err != nil {
		return "", false, err
	}
	defer done()
	clash, err := c.clashes(m)
	if err != nil {
		return "", false, err
	}
	if len(clash) == 0 {
		var kept []string
		if err := m.changes(".", func(rel string, _ os.FileInfo) error { kept = append(kept, rel); return nil }); err != nil {
			return "", false, err
		}
		if err := s.outdate(c, m, kept); err != nil {
			return "", false, err
		}
		if err := m.dir("."); err != nil {
			return "", false, err
		}
		// In one step, so that a crash leaves all of the copy or none.
		removeAll(c.dir + ".kept")
		if err := os.Rename(c.dir, c.dir+".kept"); err != nil {
			return "", false, err
		}
		removeAll(c.dir + ".kept")
		if len(kept) == 0 {
			return "No files were changed.", true, nil
		}
		return "Now in the workspace: " + listed(kept), true, nil
	}
	var b strings.Builder
	b.WriteString("Nothing was kept yet. Somebody else changed these files while you worked:\n")
	time.Sleep(clockTick)
	now := time.Now().Add(-clockTick).UnixNano()
	again := true // nothing for the task to do but finish
	for i, rel := range clash {
		if i == maxTheirs {
			fmt.Fprintf(&b, "and %d more\n", len(clash)-i) // told about next time
			break
		}
		mine, _ := text(m.from, rel)
		theirs, _ := text(m.to, rel)
		if !c.Seen[rel].Told && c.known(rel) != nil && mine != nil && theirs != nil {
			fmt.Fprintf(&b, "- %s: during the check; their edits will be merged into yours\n", rel)
			continue
		}
		again = false
		fi, e := m.to.Lstat(rel)
		c.Seen[rel] = touch{At: now, Exists: e == nil, Told: true}
		switch {
		case e != nil:
			fmt.Fprintf(&b, "- %s: they removed it\n", rel)
		case fi.Mode().IsRegular():
			f, err := m.to.Open(rel)
			if err != nil {
				return "", false, err
			}
			err = s.give(task, "theirs/"+rel, f)
			f.Close()
			if err == nil && theirs != nil {
				err = c.base(rel, theirs)
			}
			if err != nil {
				return "", false, err
			}
			fmt.Fprintf(&b, "- %s: their version is /tmp/theirs/%s\n", rel, rel)
		default:
			fmt.Fprintf(&b, "- %s: theirs is not a plain file\n", rel)
		}
	}
	if again {
		b.WriteString("Finish again.")
	} else {
		b.WriteString("Write each file whose version you were given again, so that it holds both their changes and yours. Then finish again.")
	}
	return b.String(), false, c.save()
}

func listed(names []string) string {
	if n := len(names); n > maxTheirs {
		return strings.Join(names[:maxTheirs], ", ") + fmt.Sprintf(" and %d more", n-maxTheirs)
	}
	return strings.Join(names, ", ")
}

// give puts a file into a task's /tmp. The task can write there, so links it planted
// must not lead anywhere.
func (s *Server) give(task, name string, in io.Reader) error {
	tmp := s.taskTmp("", task)
	if err := os.MkdirAll(tmp, 0o700); err != nil { // no command of the task has run yet
		return err
	}
	root, err := os.OpenRoot(tmp)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := root.MkdirAll(path.Dir(name), 0o700); err != nil {
		return err
	}
	root.Remove(name)
	out, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}

// sweepCopies clears copies nobody has used for long. An empty one stays behind, so
// that its task is told and does not go on as if it had done nothing.
func (s *Server) sweepCopies() {
	dirs, _ := filepath.Glob(filepath.Join(s.state, "copies", "*"))
	for _, d := range dirs {
		if strings.HasSuffix(d, ".kept") {
			removeAll(d)
			continue
		}
		if fi, err := os.Stat(d); err != nil || time.Since(fi.ModTime()) < keepCopy {
			continue
		}
		removeAll(d)
		if os.MkdirAll(d, 0o700) == nil {
			os.WriteFile(filepath.Join(d, "gone"), nil, 0o600)
		}
	}
}
