package hand

// file_read, file_list, file_search: the read side of Pi's four tools.
// Measured Dec 30, 2026 in the live log: 445 of 774 tool calls were
// shell, helpers 108 of 128, much of it cat/grep/ls/sed improvisation
// because no dedicated file tool existed. These are read-only, workspace
// relative, and respect the same Hide/Private masking as trusted shell;
// writing stays shell (scope, copy and merge machinery already own it).

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

func isFileTool(tool string) bool {
	return tool == "file_read" || tool == "file_list" || tool == "file_search"
}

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
	// Resolve links so a symlink cannot walk out of the workspace.
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		realWork, err := filepath.EvalSymlinks(work)
		if err != nil {
			realWork = work
		}
		if real != realWork && !strings.HasPrefix(real, realWork+string(filepath.Separator)) {
			return "", fmt.Errorf("%s leads outside the workspace", rel)
		}
		abs = real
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
		Path  string `json:"path"`
		Query string `json:"query"`
		From  int    `json:"from"`
		Lines int    `json:"lines"`
		Depth int    `json:"depth"`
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
		}
		if err != nil {
			return result{code: 1, err: err.Error()}
		}
		fmt.Fprint(out, text)
		return result{}
	}
	return run, 30 * time.Second, nil
}

func (s *Server) fileRead(work string, req Request, rel string, from, lines int) (string, error) {
	if strings.TrimSpace(rel) == "" {
		return "", errors.New("file_read needs a path; file_list shows what is here")
	}
	abs, err := s.filePath(work, req, rel)
	if err != nil {
		return "", err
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
