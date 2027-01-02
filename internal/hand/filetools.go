package hand

// file_read, file_list, file_search, file_write, file_edit: Pi's file
// tools. Measured Dec 30, 2026 in the live log: 445 of 774 tool calls
// were shell, helpers 108 of 128, much of it cat/grep/ls/sed/echo
// improvisation because no dedicated file tool existed. All five are
// workspace relative and respect the same Hide/Private masking as
// trusted shell. The writes go through the same machinery shell does:
// a sandboxed task may write only its scope (and not what another task
// is writing, nor what git reads to decide what programs to run), an
// own-copy task writes into its copy and the change lands with the
// rest of it, and a trusted task writes the real file at once, as
// trusted shell does. A link anywhere on the path is refused, so a
// write cannot be led out of the workspace or out of scope.

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"zmora/internal/core"
)

func isFileTool(tool string) bool {
	return tool == "file_read" || tool == "file_list" || tool == "file_search" ||
		tool == "file_write" || tool == "file_edit"
}

func isFileWrite(tool string) bool { return tool == "file_write" || tool == "file_edit" }

// fileRoot opens the call's workspace folder and refuses anything the
// call must not see: the hidden folder (but for Keep) and private paths
// that fall inside the workspace.
func (s *Server) filePath(work string, req Request, rel string) (string, error) {
	if rel == "" {
		rel = "."
	}
	if filepath.IsAbs(rel) || !filepath.IsLocal(rel) {
		return "", fmt.Errorf("%s is outside the workspace; file tools take workspace-relative paths, shell takes real ones in a trusted task", rel)
	}
	abs := filepath.Join(work, filepath.FromSlash(rel))
	// Resolve links so a symlink cannot walk out of the workspace. The
	// file itself may not exist yet (a write creates it), so resolve
	// the nearest part of the path that does and reattach the rest.
	realWork, err := filepath.EvalSymlinks(work)
	if err != nil {
		realWork = work
	}
	for at := abs; ; at = filepath.Dir(at) {
		real, err := filepath.EvalSymlinks(at)
		if err != nil {
			if at == work || filepath.Dir(at) == at {
				break
			}
			continue
		}
		rest, _ := filepath.Rel(at, abs)
		joined := filepath.Join(real, rest)
		if joined != realWork && !strings.HasPrefix(joined, realWork+string(filepath.Separator)) {
			return "", fmt.Errorf("%s leads outside the workspace", rel)
		}
		abs = joined
		break
	}
	keep := map[string]bool{}
	for _, k := range req.Keep {
		keep[filepath.Join(s.work, filepath.FromSlash(k))] = true
	}
	var hide []string
	if req.Hide != "" {
		hide = append(hide, filepath.Join(s.work, filepath.FromSlash(req.Hide)))
	}
	hide = append(hide, s.opt.Private...)
	for _, h := range hide {
		if abs == h || strings.HasPrefix(abs, h+string(filepath.Separator)) {
			if keep[abs] {
				continue
			}
			return "", fmt.Errorf("%s is not this task's to see", rel)
		}
	}
	return abs, nil
}

func (s *Server) fileTool(work string, req Request) (runner, time.Duration, error) {
	var in struct {
		Path    string  `json:"path"`
		Query   string  `json:"query"`
		From    int     `json:"from"`
		Lines   int     `json:"lines"`
		Depth   int     `json:"depth"`
		Content *string `json:"content"`
		Old     *string `json:"old"`
		New     *string `json:"new"`
	}
	if err := json.Unmarshal(req.Input, &in); err != nil {
		return nil, 0, err
	}
	run := func(ctx context.Context, out io.Writer, stopped func() bool) result {
		var text string
		var err error
		switch req.Tool {
		case "file_read":
			text, err = s.fileRead(work, req, in.Path, in.From, in.Lines)
		case "file_list":
			text, err = s.fileList(work, req, in.Path, in.Depth)
		case "file_search":
			text, err = s.fileSearch(work, req, in.Path, in.Query)
		case "file_write", "file_edit":
			return s.fileWrite(work, req, in.Path, in.Content, in.Old, in.New, out, stopped)
		}
		if err != nil {
			return result{code: 1, err: err.Error()}
		}
		fmt.Fprint(out, text)
		return result{}
	}
	return run, 30 * time.Second, nil
}

const maxFileWrite = 8 << 20 // bytes; file_read shows at most this much

// fileWrite is file_write and file_edit. The checks mirror what shell
// would meet in the same task, said before anything changes instead of
// undone after: masking and links always; scope, busy files and the
// git guard in the jail; the copy (and its merge on landing) for an
// own-copy task; the real file at once for a trusted one.
func (s *Server) fileWrite(work string, req Request, rel string, content, old, newText *string, out io.Writer, stopped func() bool) result {
	return s.writeFile(work, req, rel, content, old, newText, nil, "", out, stopped)
}

// writeFile is fileWrite, and also how a made file (a document, an
// edited picture) lands: same masking, scope, busy, git guard, copy
// and merge, with madeWhat saying what the bytes are instead of a diff.
func (s *Server) writeFile(work string, req Request, rel string, content, old, newText *string, made []byte, madeWhat string, out io.Writer, stopped func() bool) result {
	fail := func(err error) result { return result{code: 1, err: err.Error()} }
	rel = path.Clean(filepath.ToSlash(strings.TrimSpace(rel)))
	if rel == "." || rel == "" {
		return fail(fmt.Errorf("%s needs a file path, workspace-relative; file_list shows what is here", req.Tool))
	}
	if _, err := s.filePath(work, req, rel); err != nil {
		return fail(err)
	}
	// No link anywhere on the way: following one could land the write
	// outside the workspace, outside scope, or in a masked folder,
	// and replacing one would silently change what it pointed at.
	for at := rel; ; at = path.Dir(at) {
		if fi, err := os.Lstat(filepath.Join(work, filepath.FromSlash(at))); err == nil {
			if fi.Mode()&os.ModeSymlink != 0 {
				return fail(fmt.Errorf("%s is a link; %s writes real files — name the file it points at, if it is in the workspace", at, req.Tool))
			}
			if at == rel && fi.IsDir() {
				return fail(fmt.Errorf("%s is a folder; name a file in it", rel))
			}
		}
		if path.Dir(at) == at {
			break
		}
	}
	if !req.Trusted {
		if !core.Within(rel, req.Write) {
			return fail(fmt.Errorf("%s is outside this task's scope (%s); nothing was written", rel, strings.Join(req.Write, ", ")))
		}
		if !req.Copy && core.Within(rel, req.Busy) {
			return fail(fmt.Errorf("%s is being written by another task right now; wait, then try again", rel))
		}
		if gitGuarded(rel) {
			return fail(fmt.Errorf("%s is what git reads to decide what programs to run; only a person may change it", rel))
		}
	}
	// Where the bytes go, and what stands there now. An own-copy task
	// writes into its copy's upper layer, over the workspace file it
	// has not touched yet, exactly as its shell overlay presents it.
	target := filepath.Join(work, filepath.FromSlash(rel))
	var own *copied
	var began int64
	if req.Copy && !req.Trusted {
		var err error
		if own, err = s.openCopy(req.Task, work); err != nil {
			return fail(err)
		}
		if found, err := findRepos(work); err == nil {
			own.guard = found.guarded()
		}
		time.Sleep(clockTick)
		began = time.Now().Add(-clockTick).UnixNano()
		now := time.Now()
		os.Chtimes(own.dir, now, now) // see sweepCopies
		target = filepath.Join(own.dir, "up", filepath.FromSlash(rel))
	} else if !req.Trusted {
		// The merger's guard, plus the same shape said lexically, so a
		// repository too deep for the walk is still not written.
		if found, err := findRepos(work); err == nil && core.Within(rel, found.guarded()) {
			return fail(fmt.Errorf("%s is what git reads to decide what programs to run; only a person may change it", rel))
		}
	}
	before, existed, mode, err := currentFile(work, target, rel, own != nil)
	if err != nil {
		return fail(err)
	}
	var after string
	if made != nil {
		after = string(made)
	} else if req.Tool == "file_write" {
		if content == nil {
			return fail(errors.New(`file_write needs content: the whole new text of the file ("" for an empty file)`))
		}
		after = *content
	} else {
		if old == nil || *old == "" {
			return fail(errors.New("file_edit needs old: the exact text to replace, as file_read shows it"))
		}
		if !existed {
			return fail(fmt.Errorf("%s does not exist yet; file_write creates it", rel))
		}
		repl := ""
		if newText != nil {
			repl = *newText
		}
		if *old == repl {
			return fail(errors.New("old and new are the same; nothing to change"))
		}
		switch n := strings.Count(before, *old); {
		case n == 0:
			return fail(fmt.Errorf("old does not stand in %s exactly as given; file_read it and copy the text, spacing included — nothing was changed", rel))
		case n > 1:
			return fail(fmt.Errorf("old stands in %s %d times (lines %s); include surrounding lines so it matches once — nothing was changed", rel, n, matchLines(before, *old)))
		}
		after = strings.Replace(before, *old, repl, 1)
	}
	if req.Spare != nil && existed && before != "" && after == "" && !req.Spare.names(rel) {
		// Spare, as in the merge: a small helper does not empty a file
		// its brief never named; that is a deletion wearing a write.
		return fail(fmt.Errorf("%s is not named in this task, so emptying it is refused; write what should stand there, or leave it", rel))
	}
	if len(after) > maxFileWrite {
		return fail(fmt.Errorf("that is %d bytes; %s writes at most %d — split it, or use shell", len(after), req.Tool, maxFileWrite))
	}
	if stopped() {
		return result{code: 1, err: "stopped before anything was written"}
	}
	if err := writeAtomic(target, []byte(after), mode); err != nil {
		return fail(fmt.Errorf("%s %s: %w", req.Tool, rel, err))
	}
	verb := "replaced"
	if !existed {
		verb = "created"
	} else if req.Tool == "file_edit" {
		verb = "edited"
	}
	where := ""
	if own != nil {
		where = " in your copy; it lands with the rest when the last check passes"
	}
	if made != nil {
		fmt.Fprintf(out, "%s %s (%s, %d bytes)%s\n", verb, rel, madeWhat, len(after), where)
	} else {
		fmt.Fprintf(out, "%s %s (%d lines, %d bytes)%s\n", verb, rel, countLines(after), len(after), where)
	}
	if made == nil && existed && before != after {
		fmt.Fprint(out, diffSummary(before, after))
	}
	res := result{}
	if own != nil {
		if err := s.keepOwn(own, req, work, began, &res, out, stopped); err != nil {
			res.code, res.err = -1, "this task's copy of the files could not be handled: "+err.Error()
		}
	}
	return res
}

// currentFile is what stands at rel for this call: in a copy, the
// copy's version if it has one (a whiteout is a deletion), else the
// workspace file; otherwise the workspace file itself.
func currentFile(work, target, rel string, inCopy bool) (text string, existed bool, mode os.FileMode, err error) {
	mode = 0o644
	read := func(p string) (string, bool, error) {
		fi, err := os.Lstat(p)
		if errors.Is(err, os.ErrNotExist) {
			return "", false, nil
		} else if err != nil {
			return "", false, err
		}
		if deleted(fi) {
			return "", false, nil
		}
		if !fi.Mode().IsRegular() {
			return "", false, fmt.Errorf("%s is not a plain file", rel)
		}
		if fi.Size() > maxFileWrite {
			return "", false, fmt.Errorf("%s is %d bytes, too large to rewrite whole; shell can work on it in place", rel, fi.Size())
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return "", false, err
		}
		if !utf8.Valid(b) || strings.IndexByte(string(b), 0) >= 0 {
			return "", false, fmt.Errorf("%s looks binary; shell can inspect it", rel)
		}
		mode = fi.Mode().Perm()
		return string(b), true, nil
	}
	if text, existed, err = read(target); err != nil || existed || !inCopy {
		return text, existed, mode, err
	}
	// Untouched in the copy: the workspace file shows through. A
	// whiteout in the copy is a deletion the task already made, which
	// read() above reported as not existing; tell the two apart by
	// whether the upper path is there at all.
	if _, err := os.Lstat(target); err == nil {
		return "", false, mode, nil
	}
	text, existed, err = read(filepath.Join(work, filepath.FromSlash(rel)))
	return text, existed, mode, err
}

// writeAtomic puts the whole file in place in one rename, so a reader
// (or a crash) sees the old file or the new one, never half of either.
// Parent folders are made; the file keeps its old permissions.
func writeAtomic(target string, b []byte, mode os.FileMode) error {
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".zmora-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, err = f.Write(b)
	err = errors.Join(err, f.Chmod(mode), f.Sync(), f.Close())
	if err == nil {
		err = os.Rename(tmp, target)
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	if d, err := os.Open(dir); err == nil {
		d.Sync()
		d.Close()
	}
	return nil
}

func countLines(s string) int {
	if s == "" {
		return 0
	}
	n := strings.Count(s, "\n")
	if !strings.HasSuffix(s, "\n") {
		n++
	}
	return n
}

func matchLines(text, needle string) string {
	var lines []string
	for at := 0; ; {
		i := strings.Index(text[at:], needle)
		if i < 0 {
			break
		}
		lines = append(lines, fmt.Sprint(strings.Count(text[:at+i], "\n")+1))
		at += i + len(needle)
		if len(lines) >= 8 {
			lines = append(lines, "…")
			break
		}
	}
	return strings.Join(lines, ", ")
}

// diffSummary is the change in a few lines: how many lines went and
// came, and the changed stretch itself, capped. Common head and tail
// are trimmed first, which is exact for the one-place edits file_edit
// makes and a fair summary of a rewrite.
func diffSummary(before, after string) string {
	a, b := strings.Split(before, "\n"), strings.Split(after, "\n")
	head := 0
	for head < len(a) && head < len(b) && a[head] == b[head] {
		head++
	}
	tail := 0
	for tail < len(a)-head && tail < len(b)-head && a[len(a)-1-tail] == b[len(b)-1-tail] {
		tail++
	}
	gone, came := a[head:len(a)-tail], b[head:len(b)-tail]
	var s strings.Builder
	fmt.Fprintf(&s, "diff: %d lines removed, %d added, from line %d\n", len(gone), len(came), head+1)
	shown := 0
	for _, l := range gone {
		if shown >= 40 {
			break
		}
		fmt.Fprintf(&s, "- %s\n", clipLine(l))
		shown++
	}
	for _, l := range came {
		if shown >= 40 {
			break
		}
		fmt.Fprintf(&s, "+ %s\n", clipLine(l))
		shown++
	}
	if len(gone)+len(came) > shown {
		fmt.Fprintf(&s, "… and %d more changed lines; file_read shows the file as it stands\n", len(gone)+len(came)-shown)
	}
	return s.String()
}

func clipLine(l string) string {
	if len(l) > 200 {
		return l[:200] + "…"
	}
	return l
}

func (s *Server) fileRead(work string, req Request, rel string, from, lines int) (string, error) {
	if strings.TrimSpace(rel) == "" {
		return "", errors.New("file_read needs a path; file_list shows what is here")
	}
	abs, err := s.filePath(work, req, rel)
	if err != nil {
		return "", err
	}
	// In an own-copy task, what the copy holds is what the task sees:
	// its own writes (shell or file_write) before they land.
	if req.Copy && !req.Trusted && req.Task != "" && s.state != "" {
		upper := filepath.Join(s.state, "copies", req.Task, "up", filepath.FromSlash(path.Clean(rel)))
		if fi, err := os.Lstat(upper); err == nil {
			if deleted(fi) {
				return "", fmt.Errorf("%s is deleted in your copy", rel)
			}
			if fi.Mode().IsRegular() {
				abs = upper
			}
		}
	}
	f, err := os.Open(abs)
	if err != nil {
		return "", fmt.Errorf("file_read %s: %w (file_list shows what is here)", rel, err)
	}
	defer f.Close()
	if fi, err := f.Stat(); err == nil && fi.IsDir() {
		return "", fmt.Errorf("%s is a folder; file_list it", rel)
	}
	if from < 1 {
		from = 1
	}
	if lines < 1 || lines > 2000 {
		lines = 400
	}
	var b strings.Builder
	sc := bufio.NewScanner(io.LimitReader(f, 8<<20))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	n, shown, total := 0, 0, 0
	for sc.Scan() {
		n++
		total = n
		line := sc.Text()
		if n < from || shown >= lines {
			continue
		}
		if !utf8.ValidString(line) {
			return "", fmt.Errorf("%s looks binary; shell can inspect it", rel)
		}
		fmt.Fprintf(&b, "%d\t%s\n", n, line)
		shown++
	}
	if shown == 0 && total > 0 {
		return fmt.Sprintf("%s has %d lines; from=%d is past the end", rel, total, from), nil
	}
	if total > from+shown-1 {
		fmt.Fprintf(&b, "… %d lines in all; file_read with from=%d for more\n", total, from+shown)
	}
	return b.String(), nil
}

func (s *Server) fileList(work string, req Request, rel string, depth int) (string, error) {
	abs, err := s.filePath(work, req, rel)
	if err != nil {
		return "", err
	}
	if depth < 1 || depth > 4 {
		depth = 1
	}
	type entry struct {
		rel  string
		size int64
		dir  bool
		mod  time.Time
	}
	var entries []entry
	base := abs
	err = filepath.WalkDir(abs, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		r, _ := filepath.Rel(base, p)
		if r == "." {
			return nil
		}
		if strings.Count(r, string(filepath.Separator))+1 > depth {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if _, err := s.filePath(work, req, filepath.Join(rel, r)); err != nil {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return nil
		}
		entries = append(entries, entry{r, fi.Size(), d.IsDir(), fi.ModTime()})
		if len(entries) >= 500 {
			return filepath.SkipAll
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if len(entries) == 0 {
		return "(empty)", nil
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].mod.After(entries[j].mod) })
	var b strings.Builder
	for _, e := range entries {
		kind := fmt.Sprintf("%d bytes", e.size)
		if e.dir {
			kind = "folder"
		}
		fmt.Fprintf(&b, "%s\t%s\t%s\n", filepath.ToSlash(e.rel), kind, e.mod.Format("2006-01-02 15:04"))
	}
	if len(entries) >= 500 {
		b.WriteString("… stopped at 500; file_list a subfolder\n")
	}
	return b.String(), nil
}

func (s *Server) fileSearch(work string, req Request, rel, query string) (string, error) {
	if strings.TrimSpace(query) == "" {
		return "", errors.New("file_search needs a query: plain text to find")
	}
	abs, err := s.filePath(work, req, rel)
	if err != nil {
		return "", err
	}
	needle := strings.ToLower(query)
	var b strings.Builder
	hits, files := 0, 0
	err = filepath.WalkDir(abs, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || hits >= 100 {
			if d != nil && d.IsDir() && hits >= 100 {
				return filepath.SkipAll
			}
			return nil
		}
		r, _ := filepath.Rel(work, p)
		if _, err := s.filePath(work, req, r); err != nil {
			return nil
		}
		fi, err := d.Info()
		if err != nil || fi.Size() > 2<<20 {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil || !utf8.Valid(data) {
			return nil
		}
		files++
		for i, line := range strings.Split(string(data), "\n") {
			if strings.Contains(strings.ToLower(line), needle) {
				fmt.Fprintf(&b, "%s:%d\t%s\n", filepath.ToSlash(r), i+1, strings.TrimSpace(line))
				hits++
				if hits >= 100 {
					break
				}
			}
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if hits == 0 {
		return fmt.Sprintf("no matches for %q in %d text files", query, files), nil
	}
	if hits >= 100 {
		b.WriteString("… stopped at 100 matches; narrow the path or query\n")
	}
	return b.String(), nil
}

// gitGuarded: rel is, or is under, a git folder's hooks/config — the
// merger's guard said by shape.
func gitGuarded(rel string) bool {
	parts := strings.Split(rel, "/")
	for i, part := range parts {
		if part == ".git" && i+1 < len(parts) {
			switch parts[i+1] {
			case "hooks", "config", "commondir", "config.worktree":
				return true
			}
		}
	}
	return false
}
