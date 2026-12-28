package hand

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"syscall"

	"golang.org/x/sys/unix"

	"zmora/internal/core"
)

const maxRefused = 20 // listed per call

// merge carries the changes inside scope from an overlay's upper directory into
// the workspace and returns the ones outside it, which are left behind. Every
// access goes through os.Root, so a link cannot lead a write out of the workspace.
// Nothing in guard is changed, scope or not.
func merge(upper, work string, write, guard []string, spare *Spare) (refused, kept []string, err error) {
	from, err := os.OpenRoot(upper)
	if err != nil {
		return nil, nil, err
	}
	defer from.Close()
	to, err := os.OpenRoot(work)
	if err != nil {
		return nil, nil, err
	}
	defer to.Close()
	m := merger{from: from, to: to, upper: upper, write: write, guard: guard, spare: spare}
	err = m.dir(".")
	return m.list(), m.kept, err
}

type merger struct {
	from, to     *os.Root
	upper        string
	write, guard []string
	refused      []string
	spare        *Spare
	kept         []string // that spare kept
	sizes        map[int64][]string
}

func (m *merger) allowed(rel string) bool {
	return core.Within(rel, m.write) && !core.Within(rel, m.guard)
}

// refuse notes what was not kept, and why.
func (m *merger) refuse(what, rel string) {
	why := ", which is outside this task's scope"
	if core.Within(rel, m.guard) {
		why = ", which git reads to decide what programs to run; only a person may change it"
	}
	m.refused = append(m.refused, what+" "+rel+why)
}

func (m *merger) list() []string {
	sort.Strings(m.refused)
	if n := len(m.refused); n > maxRefused {
		return append(m.refused[:maxRefused], fmt.Sprintf("and %d more", n-maxRefused))
	}
	return m.refused
}

func (m *merger) dir(rel string) error {
	entries, err := fs.ReadDir(m.from.FS(), rel)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if err := m.entry(path.Join(rel, e.Name())); err != nil {
			return fmt.Errorf("%s: %w", path.Join(rel, e.Name()), err)
		}
	}
	return nil
}

func (m *merger) entry(rel string) error {
	fi, err := m.from.Lstat(rel)
	if err != nil {
		return err
	}
	old, oldErr := m.to.Lstat(rel)
	if oldErr != nil && !errors.Is(oldErr, os.ErrNotExist) {
		return oldErr
	}
	exists := oldErr == nil

	if !m.allowed(rel) {
		leads := false // to something in scope
		for _, w := range m.write {
			leads = leads || core.Within(w, []string{rel})
		}
		switch {
		case deleted(fi):
			if exists {
				m.refuse("delete", rel)
			}
		case fi.IsDir() && exists && old.IsDir() && !m.opaque(rel):
			return m.dir(rel)
		case fi.IsDir() && leads && !exists:
			if err := m.to.Mkdir(rel, fi.Mode().Perm()|0o700); err != nil {
				return err
			}
			return m.dir(rel)
		case exists && m.same(rel, fi, old):
		default:
			m.refuse("write", rel)
		}
		return nil
	}

	if goes := exists && (deleted(fi) || fi.IsDir() != old.IsDir() || (fi.IsDir() && m.opaque(rel))); goes || exists && emptied(fi, old) {
		lost, err := m.spared(rel)
		if err != nil {
			return err
		}
		if len(lost) > 0 {
			m.keepBack(lost)
			if fi.IsDir() && old.IsDir() {
				return m.dir(rel) // what is new in it is added
			}
			return nil
		}
		if !goes {
			return m.file(rel, fi)
		}
		if err := m.to.RemoveAll(rel); err != nil {
			return err
		}
		exists = false
	}
	switch {
	case deleted(fi):
		return nil
	case fi.IsDir():
		if !exists {
			if err := m.to.Mkdir(rel, fi.Mode().Perm()|0o700); err != nil {
				return err
			}
		}
		return m.dir(rel)
	case fi.Mode()&os.ModeSymlink != 0:
		target, err := m.from.Readlink(rel)
		if err != nil {
			return err
		}
		if exists {
			if err := m.to.Remove(rel); err != nil {
				return err
			}
		}
		return m.to.Symlink(target, rel)
	case fi.Mode().IsRegular():
		return m.file(rel, fi)
	}
	m.refuse("special file", rel)
	return nil
}

// file replaces the target in one step, so nobody reads half of it.
func (m *merger) file(rel string, fi os.FileInfo) error {
	src, err := m.from.Open(rel)
	if err != nil {
		return err
	}
	defer src.Close()
	tmp := path.Join(path.Dir(rel), ".zmora-"+path.Base(rel)+".tmp")
	if len(path.Base(tmp)) > 255 {
		tmp = path.Join(path.Dir(rel), ".zmora.tmp")
	}
	m.to.Remove(tmp)
	dst, err := m.to.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(dst, src)
	if err == nil {
		err = dst.Chmod(fi.Mode().Perm())
	}
	if e := dst.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = m.to.Chtimes(tmp, fi.ModTime(), fi.ModTime())
	}
	if err == nil {
		err = m.to.Rename(tmp, rel)
	}
	if err != nil {
		m.to.Remove(tmp)
	}
	return err
}

// deleted recognises the overlay's marker for a removed path.
func deleted(fi os.FileInfo) bool {
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && fi.Mode()&os.ModeCharDevice != 0 && st.Rdev == 0
}

const opaque = "user.overlay.opaque"

// opaque: the directory replaced one that was removed, whose contents are gone.
func (m *merger) opaque(rel string) bool {
	b := make([]byte, 1)
	n, err := unix.Lgetxattr(filepath.Join(m.upper, rel), opaque, b)
	return err == nil && n == 1 && b[0] == 'y'
}

// same tells a file that was only opened for writing from one that changed.
func (m *merger) same(rel string, a, b os.FileInfo) bool {
	if a.Mode() != b.Mode() || a.Size() != b.Size() {
		return false
	}
	if a.Mode()&os.ModeSymlink != 0 {
		x, e1 := m.from.Readlink(rel)
		y, e2 := m.to.Readlink(rel)
		return e1 == nil && e2 == nil && x == y
	}
	if !a.Mode().IsRegular() {
		return false
	}
	return m.equal(rel, rel)
}

// equal: a file in the layer holds what one in the workspace does.
func (m *merger) equal(from, to string) bool {
	f, err := m.from.Open(from)
	if err != nil {
		return false
	}
	defer f.Close()
	g, err := m.to.Open(to)
	if err != nil {
		return false
	}
	defer g.Close()
	x, y := make([]byte, 64<<10), make([]byte, 64<<10)
	for {
		n, e1 := io.ReadFull(f, x)
		k, e2 := io.ReadFull(g, y)
		if !bytes.Equal(x[:n], y[:k]) {
			return false
		}
		if e1 != nil || e2 != nil {
			return errors.Is(e1, io.EOF) || errors.Is(e1, io.ErrUnexpectedEOF)
		}
	}
}

// removeAll also clears the overlay's own directory, which has no permissions.
func removeAll(dir string) {
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if d != nil && d.IsDir() {
			os.Chmod(p, 0o700)
		}
		return nil
	})
	os.RemoveAll(dir)
}
