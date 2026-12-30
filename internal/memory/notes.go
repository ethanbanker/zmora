package memory

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"zmora/internal/core"
)

// NoteScope is one grant on a folder of .md notes. Paths are relative to Root with
// forward slashes. Nothing is included by default.
type NoteScope struct {
	Root    string
	Include []string // folders or notes; "." for all
	// Exclude wins over Include and Write, whatever the case. A name without a
	// slash is excluded at every depth.
	Exclude   []string
	Write     []string // what may be written; it must be included too
	Changelog string   // note that gets a line for every write; required for writing
}

const maxNote = 1 << 20

var (
	ErrOutside = errors.New("outside the notes this task may use")
	ErrChanged = errors.New("the note changed since it was read; read it again")
)

type Note struct {
	Path string
	Text string
	Hash string // give it back when writing
}

type NoteWritten struct {
	Path   string `json:"path"`
	Before string `json:"before,omitempty"` // hash; empty for a new note
	After  string `json:"after"`
	By     string `json:"by"`
	What   string `json:"what"`
	// Diff is the line diff of an update, when the writer gave one, so the
	// record shows what changed and not only that it did. Capped by caller.
	Diff string `json:"diff,omitempty"`
	// MovedTo is set instead of After when the note was archived: it is the
	// same text under a new path, never deleted.
	MovedTo string `json:"moved_to,omitempty"`
}

// Notes is an open grant. Every path goes through walk, component by component,
// and links are never followed.
type Notes struct {
	mu   sync.Mutex
	sc   NoteScope
	root *os.Root
}

func OpenNotes(sc NoteScope) (*Notes, error) {
	for _, list := range []*[]string{&sc.Include, &sc.Exclude, &sc.Write} {
		*list = slices.Clone(*list)
		for i, p := range *list {
			c := strings.TrimSuffix(strings.TrimPrefix(p, "./"), "/")
			(*list)[i] = c
			if c == "." || (list == &sc.Exclude && strings.HasPrefix(c, ".") && plain(c[1:]) == nil) {
				continue // hidden folders are out of reach anyway
			}
			// Without this a slip in Exclude would silently exclude nothing.
			if plain(c) != nil {
				return nil, fmt.Errorf("notes: %q is not a plain path inside the folder", p)
			}
		}
	}
	if len(sc.Write) > 0 && plain(sc.Changelog) != nil {
		return nil, errors.New("notes: writing needs a changelog note")
	}
	root, err := os.OpenRoot(sc.Root)
	if err != nil {
		return nil, fmt.Errorf("notes: %w", err)
	}
	return &Notes{sc: sc, root: root}, nil
}

func (n *Notes) Close() error { return n.root.Close() }

// plain refuses every path that is not written in the one obvious way, and names
// that another system could read as a different one.
func plain(p string) error {
	if p == "" || !utf8.ValidString(p) || path.IsAbs(p) || path.Clean(p) != p {
		return ErrOutside
	}
	for _, c := range strings.Split(p, "/") {
		if strings.HasPrefix(c, ".") || strings.HasSuffix(c, ".") || strings.TrimSpace(c) != c {
			return ErrOutside // "..", hidden folders such as a trash, "People. "
		}
		for _, r := range c {
			// Combining marks give one name two spellings; format characters are
			// invisible; ~ and : are short names and streams elsewhere.
			if unicode.Is(unicode.M, r) || unicode.Is(unicode.C, r) || (unicode.IsSpace(r) && r != ' ') || strings.ContainsRune(`\:~`, r) {
				return ErrOutside
			}
		}
	}
	return nil
}

func fold(s string) string { return strings.ToLower(strings.ToUpper(s)) }

func under(p string, list []string) bool {
	for _, x := range list {
		if x == "." || p == x || strings.HasPrefix(p, x+"/") {
			return true
		}
	}
	return false
}

func (n *Notes) excluded(p string) bool {
	p = fold(p)
	for _, x := range n.sc.Exclude {
		x = fold(x)
		if x == "." || under(p, []string{x}) || (!strings.Contains(x, "/") && slices.Contains(strings.Split(p, "/"), x)) {
			return true
		}
	}
	return false
}

// hidden says whether a file is one of the excluded ones under another name, such
// as a second mount or the target of a link. It asks for their identity only and
// does not open them.
func (n *Notes) hidden(fi fs.FileInfo) bool {
	for _, x := range n.sc.Exclude {
		if a, err := n.root.Lstat(x); err == nil && os.SameFile(a, fi) {
			return true
		}
		if a, err := n.root.Stat(x); err == nil && os.SameFile(a, fi) {
			return true
		}
	}
	return false
}

// walk opens the folder a path is in, checking each part before it is opened and
// again after. The caller closes the folder. fi is nil if the note does not exist.
func (n *Notes) walk(p string, allowed []string) (dir *os.Root, base string, fi fs.FileInfo, err error) {
	if plain(p) != nil || !strings.HasSuffix(p, ".md") || !under(p, allowed) || n.excluded(p) {
		return nil, "", nil, ErrOutside
	}
	if dir, err = n.root.OpenRoot("."); err != nil {
		return nil, "", nil, err
	}
	parts := strings.Split(p, "/")
	for i, c := range parts {
		fi, err = n.entry(dir, c, nil)
		if i == len(parts)-1 {
			if err == nil && fi != nil && !fi.Mode().IsRegular() {
				err = ErrOutside
			}
			if err != nil {
				dir.Close()
				return nil, "", nil, err
			}
			return dir, c, fi, nil
		}
		if err == nil && fi == nil {
			err = fmt.Errorf("%s: %w", path.Join(parts[:i+1]...), fs.ErrNotExist)
		}
		if err == nil && !fi.IsDir() {
			err = ErrOutside
		}
		var next *os.Root
		if err == nil {
			next, err = dir.OpenRoot(c)
		}
		dir.Close()
		if err != nil {
			return nil, "", nil, err
		}
		if now, err := next.Stat("."); err != nil || !os.SameFile(fi, now) {
			next.Close()
			return nil, "", nil, ErrOutside // swapped for a link in between
		}
		dir = next
	}
	return nil, "", nil, ErrOutside
}

// entry looks up one name exactly as the folder spells it, so a file system that
// ignores case cannot be used to reach a note by another spelling. names is the
// folder's list if the caller has just read it, else nil.
func (n *Notes) entry(dir *os.Root, name string, names []string) (fs.FileInfo, error) {
	fi, err := dir.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if names == nil {
		if names, err = list(dir); err != nil {
			return nil, err
		}
	}
	if !slices.Contains(names, name) || n.hidden(fi) {
		return nil, ErrOutside
	}
	// A second hard link would be the same note under an allowed name.
	if st, ok := fi.Sys().(*syscall.Stat_t); !fi.IsDir() && (!ok || st.Nlink > 1) {
		return nil, fmt.Errorf("%w: the file has more than one name", ErrOutside)
	}
	return fi, nil
}

func list(dir *os.Root) ([]string, error) {
	f, err := dir.Open(".")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.Readdirnames(-1)
}

func content(dir *os.Root, base string, fi fs.FileInfo) (string, error) {
	f, err := dir.OpenFile(base, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if now, err := f.Stat(); err != nil || !os.SameFile(fi, now) {
		return "", ErrOutside
	}
	b, err := io.ReadAll(io.LimitReader(f, maxNote+1))
	if err == nil && len(b) > maxNote {
		err = fmt.Errorf("the note is larger than %d bytes", maxNote)
	}
	return string(b), err
}

func hashText(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func (n *Notes) Read(p string) (Note, error) {
	dir, base, fi, err := n.walk(p, n.sc.Include)
	if err != nil {
		return Note{}, fmt.Errorf("%q: %w", p, err)
	}
	defer dir.Close()
	if fi == nil {
		return Note{}, fmt.Errorf("%q: %w", p, fs.ErrNotExist)
	}
	text, err := content(dir, base, fi)
	if err != nil {
		return Note{}, fmt.Errorf("%q: %w", p, err)
	}
	return Note{p, text, hashText(text)}, nil
}

// Entry is a note as listed: where, how big, and when it last changed, so
// a listing can flag what nobody has touched in a long time.
type Entry struct {
	Path    string
	Size    int64
	Changed time.Time
}

// Entries lists every note this grant can read, with its age. Excluded
// folders are not entered.
func (n *Notes) Entries() ([]Entry, error) {
	var out []Entry
	err := n.visit(func(p string, fi fs.FileInfo) {
		out = append(out, Entry{p, fi.Size(), fi.ModTime()})
	})
	return out, err
}

// List names every note this grant can read. Excluded folders are not entered.
func (n *Notes) List() ([]string, error) {
	var out []string
	err := n.visit(func(p string, fi fs.FileInfo) { out = append(out, p) })
	return out, err
}

func (n *Notes) visit(found func(string, fs.FileInfo)) error {
	var visit func(dir *os.Root, at string) error
	visit = func(dir *os.Root, at string) error {
		names, err := list(dir)
		if err != nil {
			return err
		}
		slices.Sort(names)
		for _, c := range names {
			p := path.Join(at, c)
			// A folder above an included one is entered but its notes are not listed.
			if plain(p) != nil || n.excluded(p) || !(under(p, n.sc.Include) || above(p, n.sc.Include)) {
				continue
			}
			fi, err := n.entry(dir, c, names)
			if errors.Is(err, ErrOutside) || (err == nil && fi == nil) {
				continue
			}
			if err != nil {
				return err
			}
			if fi.Mode().IsRegular() && strings.HasSuffix(c, ".md") && under(p, n.sc.Include) {
				found(p, fi)
			}
			if !fi.IsDir() {
				continue
			}
			next, err := dir.OpenRoot(c)
			if err != nil {
				return err
			}
			if now, serr := next.Stat("."); serr == nil && os.SameFile(fi, now) {
				err = visit(next, p)
			}
			next.Close()
			if err != nil {
				return err
			}
		}
		return nil
	}
	return visit(n.root, "")
}

func above(p string, list []string) bool {
	return slices.ContainsFunc(list, func(x string) bool { return strings.HasPrefix(x, p+"/") })
}

// Write replaces a note, or creates it when seen is empty, and adds a line to the
// changelog. seen is the hash from Read. The event is for the log also when the
// error is about the changelog: the note was written by then.
func (n *Notes) Write(g Grant, p, text, seen, by, what string, now time.Time) (core.Event, error) {
	return n.write(g, p, text, seen, by, what, "", now)
}

// WriteDiff is Write with the line diff carried on the event, so the record
// of an update shows what changed. The caller caps its size.
func (n *Notes) WriteDiff(g Grant, p, text, seen, by, what, diff string, now time.Time) (core.Event, error) {
	return n.write(g, p, text, seen, by, what, diff, now)
}

func (n *Notes) write(g Grant, p, text, seen, by, what, diff string, now time.Time) (core.Event, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	fail := func(err error) (core.Event, error) { return core.Event{}, fmt.Errorf("%q: %w", p, err) }
	what, by = oneLine(what), oneLine(by)
	switch {
	case !g.writes(g.Profile):
		return fail(errors.New("no profile"))
	case what == "" || by == "":
		return fail(errors.New("say who changes it and what changes"))
	case !utf8.ValidString(text) || len(text) > maxNote:
		return fail(fmt.Errorf("a note is text of at most %d bytes", maxNote))
	case fold(p) == fold(n.sc.Changelog):
		return fail(errors.New("the changelog only gets lines added"))
	case !under(p, n.sc.Include):
		return fail(ErrOutside)
	}
	dir, base, fi, err := n.walk(p, n.sc.Write)
	if err != nil {
		return fail(err)
	}
	defer dir.Close()
	// Open the changelog first: a write that cannot be recorded must not happen.
	log, err := n.changelog()
	if err != nil {
		return fail(fmt.Errorf("changelog: %w", err))
	}
	defer log.Close()

	mode := fs.FileMode(0o644)
	unchanged := func() error {
		if fi == nil {
			names, err := list(dir)
			if err == nil && slices.ContainsFunc(names, func(x string) bool { return fold(x) == fold(base) }) {
				return ErrChanged // it, or one that differs only in case, exists
			}
			return err
		}
		old, err := content(dir, base, fi)
		if err == nil && hashText(old) != seen {
			return ErrChanged
		}
		return err
	}
	if (fi == nil) != (seen == "") {
		return fail(ErrChanged)
	}
	if fi != nil {
		mode = fi.Mode().Perm()
	}
	if err := unchanged(); err != nil {
		return fail(err)
	}
	tmp := ".zmora-" + hashText(p + now.String())[:16]
	if err := replace(dir, tmp, base, text, mode, unchanged); err != nil {
		dir.Remove(tmp)
		return fail(err)
	}
	ev := event(g.Profile, EvNoteWritten, NoteWritten{Path: p, Before: seen, After: hashText(text), By: by, What: what, Diff: diff})
	if _, err := fmt.Fprintf(log, "\n- %s %s: %s (%s)", now.UTC().Format("2006-01-02 15:04"), p, what, by); err != nil {
		return ev, fmt.Errorf("%q was written, but not the changelog: %w", p, err)
	}
	return ev, nil
}

// Move renames a note inside the grant (archiving is the use: under
// Archive/, never deleted), creating the folders it lands in, and adds a
// changelog line. Both paths go through the same jail as a write, the
// destination must not exist, and the changelog itself cannot move.
func (n *Notes) Move(g Grant, p, to, by, what string, now time.Time) (core.Event, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	fail := func(err error) (core.Event, error) { return core.Event{}, fmt.Errorf("%q: %w", p, err) }
	what, by = oneLine(what), oneLine(by)
	switch {
	case !g.writes(g.Profile):
		return fail(errors.New("no profile"))
	case what == "" || by == "":
		return fail(errors.New("say who moves it and why"))
	case fold(p) == fold(n.sc.Changelog) || fold(to) == fold(n.sc.Changelog):
		return fail(errors.New("the changelog stays where it is"))
	case fold(p) == fold(to):
		return fail(errors.New("that is where it already is"))
	}
	dir, base, fi, err := n.walk(p, n.sc.Write)
	if err != nil {
		return fail(err)
	}
	defer dir.Close()
	if fi == nil {
		return fail(fs.ErrNotExist)
	}
	// Make the folders it lands in, one plain component at a time, then
	// walk the destination like any write: excluded and linked folders
	// refuse there.
	parts := strings.Split(to, "/")
	cur, err := n.root.OpenRoot(".")
	if err != nil {
		return fail(err)
	}
	for _, c := range parts[:len(parts)-1] {
		if plain(c) != nil {
			cur.Close()
			return fail(ErrOutside)
		}
		if err := cur.Mkdir(c, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
			cur.Close()
			return fail(err)
		}
		next, err := cur.OpenRoot(c)
		cur.Close()
		if err != nil {
			return fail(err)
		}
		cur = next
	}
	cur.Close()
	dst, dbase, dfi, err := n.walk(to, n.sc.Write)
	if err != nil {
		return fail(err)
	}
	defer dst.Close()
	if dfi != nil {
		return fail(fmt.Errorf("%s already exists; nothing was moved over it", to))
	}
	if names, err := list(dst); err == nil && slices.ContainsFunc(names, func(x string) bool { return fold(x) == fold(dbase) }) {
		return fail(ErrChanged)
	}
	log, err := n.changelog()
	if err != nil {
		return fail(fmt.Errorf("changelog: %w", err))
	}
	defer log.Close()
	text, err := content(dir, base, fi)
	if err != nil {
		return fail(err)
	}
	// Rename within the root by relative paths: both ends were walked and
	// checked, and os.Root refuses a link out of the tree either way.
	if err := n.root.Rename(p, to); err != nil {
		return fail(err)
	}
	ev := event(g.Profile, EvNoteWritten, NoteWritten{Path: p, Before: hashText(text), After: hashText(text), By: by, What: what, MovedTo: to})
	if _, err := fmt.Fprintf(log, "\n- %s %s -> %s: %s (%s)", now.UTC().Format("2006-01-02 15:04"), p, to, what, by); err != nil {
		return ev, fmt.Errorf("%q was moved, but not the changelog: %w", p, err)
	}
	return ev, nil
}

// replace writes beside the note and renames, so a crash leaves the old or the new
// text and never half of one.
func replace(dir *os.Root, tmp, base, text string, mode fs.FileMode, unchanged func() error) error {
	f, err := dir.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	_, err = f.WriteString(text)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = unchanged() // once more, as late as possible
	}
	if err == nil {
		err = dir.Rename(tmp, base)
	}
	return err
}

func (n *Notes) changelog() (*os.File, error) {
	dir, base, fi, err := n.walk(n.sc.Changelog, []string{n.sc.Changelog})
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	if fi == nil {
		return dir.OpenFile(base, os.O_WRONLY|os.O_APPEND|os.O_CREATE|os.O_EXCL, 0o644)
	}
	f, err := dir.OpenFile(base, os.O_WRONLY|os.O_APPEND|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	if now, err := f.Stat(); err != nil || !os.SameFile(fi, now) {
		f.Close()
		return nil, ErrOutside
	}
	return f, nil
}

func oneLine(s string) string { return clip(strings.Join(strings.Fields(s), " "), 300) }
