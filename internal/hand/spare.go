package hand

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"golang.org/x/sys/unix"
)

// Spare keeps a model that guesses from deleting what nobody asked it to. A file that
// was there before the task goes only if the task names it, and a folder if the task says
// to delete it. Files the task made, empty
// files, and files that are still there under another name are its own business.
type Spare struct {
	Asked string `json:"asked"`           // the words of the task
	Since int64  `json:"since,omitempty"` // when it began, in Unix nanoseconds; what changed later is its own
}

// spared says which files would be lost if rel went from the workspace. A folder that
// was replaced by a new one of the same name only loses what the new one lacks.
func (m *merger) spared(rel string) (out []string, err error) {
	if m.spare == nil {
		return nil, nil
	}
	_, inGit, _ := strings.Cut("/"+rel, "/.git/")
	if inGit != "" {
		return nil, nil
	}
	err = fs.WalkDir(m.to.FS(), rel, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && m.spare.folder(p) {
			return fs.SkipDir
		}
		if !d.Type().IsRegular() {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		if fi.Size() == 0 || m.spare.names(p) || m.spare.Since > 0 && changeTime(fi) >= m.spare.Since {
			return nil
		}
		if now, e := m.from.Lstat(p); e == nil && now.Mode().IsRegular() && now.Size() > 0 {
			return nil
		}
		if moved, err := m.moved(p, fi); moved || err != nil {
			return err
		}
		out = append(out, p)
		return nil
	})
	return out, err
}

// moved: a file with the same contents was written elsewhere.
func (m *merger) moved(rel string, fi os.FileInfo) (bool, error) {
	if m.sizes == nil {
		m.sizes = map[int64][]string{}
		err := fs.WalkDir(m.from.FS(), ".", func(p string, d fs.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() {
				return err
			}
			x, err := d.Info()
			if err == nil {
				m.sizes[x.Size()] = append(m.sizes[x.Size()], p)
			}
			return err
		})
		if err != nil {
			return false, err
		}
	}
	for _, p := range m.sizes[fi.Size()] {
		if p != rel && m.allowed(p) && m.equal(p, rel) {
			return true, nil
		}
	}
	return false, nil
}

func (m *merger) keepBack(files []string) {
	for _, f := range files {
		m.kept = append(m.kept, f)
		m.refused = append(m.refused, "delete "+f+", which the task does not name")
	}
}

// emptied: the file is still there, without anything in it.
func emptied(now, was os.FileInfo) bool {
	return now.Mode().IsRegular() && was.Mode().IsRegular() && now.Size() == 0 && was.Size() > 0
}

// giveBack puts what the task's own copy lost without being asked back into it.
func (m *merger) giveBack() error {
	if m.spare == nil {
		return nil
	}
	var undo []string
	err := m.changes(".", func(rel string, fi os.FileInfo) error {
		was, err := m.to.Lstat(rel)
		if err != nil || !m.allowed(rel) || !(deleted(fi) || emptied(fi, was) || fi.IsDir() != was.IsDir() || fi.IsDir()) {
			return nil
		}
		lost, err := m.spared(rel)
		if len(lost) > 0 {
			m.keepBack(lost)
			undo = append(undo, rel)
		}
		return err
	})
	for _, rel := range undo {
		if err == nil && m.opaque(rel) { // what is new in it stays
			err = unix.Lremovexattr(filepath.Join(m.upper, rel), opaque)
		} else if err == nil {
			err = m.from.RemoveAll(rel)
		}
	}
	return err
}

// names: the text has the file's name or path in it as a whole word, or a pattern or an
// ending that fits it, such as *.tmp or .tmp.
func (s *Spare) names(rel string) bool {
	base, ext := path.Base(rel), path.Ext(rel)
	for _, n := range []string{rel, base} {
		for from := 0; ; {
			i := strings.Index(s.Asked[from:], n)
			if i < 0 {
				break
			}
			i += from
			from = i + 1
			if (i == 0 || !inName(s.Asked[i-1])) && endsName(s.Asked[i+len(n):]) {
				return true
			}
		}
	}
	for _, w := range strings.FieldsFunc(s.Asked, func(r rune) bool { return strings.ContainsRune(" \t\n\r\"'`,;:()", r) }) {
		w = strings.TrimRight(w, ".!?")
		if ext != "" && ext != base && w == ext {
			return true
		}
		if strings.Trim(w, "*./") == "" || !strings.Contains(w, "*") {
			continue // "*" alone says nothing about which
		}
		for _, n := range []string{rel, base} {
			if ok, _ := path.Match(w, n); ok {
				return true
			}
		}
	}
	return false
}

// goesRE finds what a text says to delete by itself: "remove the folder x", "rm -rf x".
var goesRE = regexp.MustCompile("(?i)\\b(?:delete|remove|erase|drop|rm)\\s+(?:(?:the|a|whole|entire|old|empty|folder|directory|called|named|-[a-z]+)\\s+)*[\"'`]?([^\\s\"'`,;:]+)")

// folder: the text says that this folder goes. Its name alone may only say where to work.
func (s *Spare) folder(rel string) bool {
	for _, m := range goesRE.FindAllStringSubmatch(s.Asked, -1) {
		if n := path.Clean(strings.TrimRight(m[1], ".!?/")); n == rel || n == path.Base(rel) {
			return true
		}
	}
	return false
}

func inName(c byte) bool {
	return c == '_' || c == '-' || c == '.' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
}

// endsName: a full stop may end the sentence rather than begin an ending.
func endsName(rest string) bool {
	if rest == "" || !inName(rest[0]) {
		return true
	}
	return rest[0] == '.' && (len(rest) == 1 || !inName(rest[1]))
}
