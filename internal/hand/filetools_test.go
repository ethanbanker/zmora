package hand

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFileTools(t *testing.T) {
	work := t.TempDir()
	os.MkdirAll(filepath.Join(work, "notes"), 0o755)
	os.WriteFile(filepath.Join(work, "notes", "a.md"), []byte("one\ntwo dogs\nthree\n"), 0o644)
	os.WriteFile(filepath.Join(work, "secret.txt"), []byte("hidden\n"), 0o644)
	s := &Server{work: work}
	req := Request{Tool: "file_read", Hide: "secret.txt"}

	got, err := s.fileRead(work, req, "notes/a.md", 2, 1)
	if err != nil || !strings.Contains(got, "2\ttwo dogs") {
		t.Fatalf("fileRead = %q, %v", got, err)
	}
	if _, err := s.fileRead(work, req, "../etc/passwd", 0, 0); err == nil {
		t.Fatal("escape not refused")
	}
	if _, err := s.fileRead(work, req, "secret.txt", 0, 0); err == nil {
		t.Fatal("hidden file not refused")
	}
	list, err := s.fileList(work, req, "", 2)
	if err != nil || !strings.Contains(list, "notes/a.md") || strings.Contains(list, "secret.txt") {
		t.Fatalf("fileList = %q, %v", list, err)
	}
	hits, err := s.fileSearch(work, req, "", "DOGS")
	if err != nil || !strings.Contains(hits, "notes/a.md:2") {
		t.Fatalf("fileSearch = %q, %v", hits, err)
	}
}

func strp(s string) *string { return &s }

func writeCall(t *testing.T, s *Server, work string, req Request, rel string, content, old, newText *string) (string, result) {
	t.Helper()
	var out strings.Builder
	res := s.fileWrite(work, req, rel, content, old, newText, &out, func() bool { return false })
	return out.String(), res
}

func TestFileWriteEdit(t *testing.T) {
	work := t.TempDir()
	s := &Server{work: work, state: t.TempDir()}
	trusted := Request{Tool: "file_write", Trusted: true}

	out, res := writeCall(t, s, work, trusted, "notes/a.md", strp("one\ntwo\n"), nil, nil)
	if res.code != 0 || !strings.Contains(out, "created notes/a.md") {
		t.Fatalf("create = %q %+v", out, res)
	}
	if b, _ := os.ReadFile(filepath.Join(work, "notes", "a.md")); string(b) != "one\ntwo\n" {
		t.Fatalf("content = %q", b)
	}
	// Replace whole file: diff summary, no temp litter.
	out, res = writeCall(t, s, work, trusted, "notes/a.md", strp("one\nTWO\nthree\n"), nil, nil)
	if res.code != 0 || !strings.Contains(out, "replaced") || !strings.Contains(out, "- two") || !strings.Contains(out, "+ TWO") {
		t.Fatalf("replace = %q %+v", out, res)
	}
	if left, _ := filepath.Glob(filepath.Join(work, "notes", ".zmora-*")); len(left) != 0 {
		t.Fatalf("temp litter %v", left)
	}
	// Exact edit once.
	edit := Request{Tool: "file_edit", Trusted: true}
	out, res = writeCall(t, s, work, edit, "notes/a.md", nil, strp("TWO"), strp("2"))
	if res.code != 0 || !strings.Contains(out, "edited") {
		t.Fatalf("edit = %q %+v", out, res)
	}
	// No match and ambiguous match refuse, file untouched.
	if _, res = writeCall(t, s, work, edit, "notes/a.md", nil, strp("nope"), strp("x")); res.code == 0 {
		t.Fatal("no-match edit not refused")
	}
	os.WriteFile(filepath.Join(work, "dup.txt"), []byte("x\nx\n"), 0o644)
	_, res = writeCall(t, s, work, edit, "dup.txt", nil, strp("x"), strp("y"))
	if res.code == 0 || !strings.Contains(res.err, "2 times") {
		t.Fatalf("ambiguous edit = %+v", res)
	}
	if b, _ := os.ReadFile(filepath.Join(work, "dup.txt")); string(b) != "x\nx\n" {
		t.Fatalf("ambiguous edit changed file: %q", b)
	}
	// Escape, absolute, folder, missing content.
	for _, rel := range []string{"../out.txt", "/etc/passwd", "notes"} {
		if _, res = writeCall(t, s, work, trusted, rel, strp("x"), nil, nil); res.code == 0 {
			t.Fatalf("write %s not refused", rel)
		}
	}
	if _, res = writeCall(t, s, work, trusted, "b.txt", nil, nil, nil); res.code == 0 {
		t.Fatal("missing content not refused")
	}
	// Hidden and private paths refuse even trusted.
	hidden := Request{Tool: "file_write", Trusted: true, Hide: "people"}
	if _, res = writeCall(t, s, work, hidden, "people/ada/x.txt", strp("x"), nil, nil); res.code == 0 {
		t.Fatal("hidden write not refused")
	}
	s.opt.Private = []string{filepath.Join(work, "priv")}
	if _, res = writeCall(t, s, work, trusted, "priv/x.txt", strp("x"), nil, nil); res.code == 0 {
		t.Fatal("private write not refused")
	}
	s.opt.Private = nil
	// Symlink file and symlinked parent refuse, target untouched.
	outside := t.TempDir()
	os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("s\n"), 0o644)
	os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(work, "link.txt"))
	os.Symlink(outside, filepath.Join(work, "linkdir"))
	for _, rel := range []string{"link.txt", "linkdir/new.txt", "linkdir/secret.txt"} {
		if _, res = writeCall(t, s, work, trusted, rel, strp("pwned"), nil, nil); res.code == 0 {
			t.Fatalf("symlink write %s not refused", rel)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(outside, "secret.txt")); string(b) != "s\n" {
		t.Fatalf("symlink target changed: %q", b)
	}
	if _, err := os.Stat(filepath.Join(outside, "new.txt")); !os.IsNotExist(err) {
		t.Fatal("write escaped through symlinked parent")
	}
}

func TestFileWriteScopeBusyCopy(t *testing.T) {
	work := t.TempDir()
	s := &Server{work: work, state: t.TempDir()}
	os.WriteFile(filepath.Join(work, "in.txt"), []byte("old\n"), 0o644)
	os.WriteFile(filepath.Join(work, "out.txt"), []byte("old\n"), 0o644)

	jailed := Request{Tool: "file_write", Sandboxed: true, Write: []string{"in.txt", "made"}}
	if _, res := writeCall(t, s, work, jailed, "out.txt", strp("new\n"), nil, nil); res.code == 0 || !strings.Contains(res.err, "outside this task's scope") {
		t.Fatalf("out of scope = %+v", res)
	}
	if b, _ := os.ReadFile(filepath.Join(work, "out.txt")); string(b) != "old\n" {
		t.Fatal("out-of-scope file changed")
	}
	busy := jailed
	busy.Busy = []string{"in.txt"}
	if _, res := writeCall(t, s, work, busy, "in.txt", strp("new\n"), nil, nil); res.code == 0 || !strings.Contains(res.err, "another task") {
		t.Fatalf("busy = %+v", res)
	}
	if out, res := writeCall(t, s, work, jailed, "made/deep/x.txt", strp("hi\n"), nil, nil); res.code != 0 || !strings.Contains(out, "created") {
		t.Fatalf("in scope = %q %+v", out, res)
	}
	// Read-only scope (no write paths) refuses everything.
	ro := Request{Tool: "file_write", Sandboxed: true}
	if _, res := writeCall(t, s, work, ro, "in.txt", strp("new\n"), nil, nil); res.code == 0 {
		t.Fatal("read-only write not refused")
	}
	// Spare: a small helper does not empty a file its brief never named.
	spare := jailed
	spare.Spare = &Spare{Asked: "update in.txt please"}
	if _, res := writeCall(t, s, work, spare, "in.txt", strp(""), nil, nil); res.code != 0 {
		t.Fatalf("named emptying refused: %+v", res)
	}
	os.WriteFile(filepath.Join(work, "made", "keep.txt"), []byte("keep\n"), 0o644)
	if _, res := writeCall(t, s, work, spare, "made/keep.txt", strp(""), nil, nil); res.code == 0 {
		t.Fatal("unnamed emptying not refused")
	}

	// Own copy: writes stay in the copy until landing, file_read sees
	// them, and the workspace is untouched meanwhile.
	os.WriteFile(filepath.Join(work, "in.txt"), []byte("base\n"), 0o644)
	copyReq := Request{Tool: "file_edit", Sandboxed: true, Copy: true, Task: "t1", Write: []string{"in.txt"}}
	out, res := writeCall(t, s, work, copyReq, "in.txt", nil, strp("base"), strp("mine"))
	if res.code != 0 || !strings.Contains(out, "in your copy") {
		t.Fatalf("copy edit = %q %+v", out, res)
	}
	if b, _ := os.ReadFile(filepath.Join(work, "in.txt")); string(b) != "base\n" {
		t.Fatalf("copy write leaked to workspace: %q", b)
	}
	got, err := s.fileRead(work, Request{Tool: "file_read", Copy: true, Task: "t1"}, "in.txt", 0, 0)
	if err != nil || !strings.Contains(got, "mine") {
		t.Fatalf("copy fileRead = %q %v", got, err)
	}
	// A second edit builds on the copy's version, not the workspace's.
	if _, res := writeCall(t, s, work, copyReq, "in.txt", nil, strp("mine"), strp("mine2")); res.code != 0 {
		t.Fatalf("second copy edit = %+v", res)
	}
	// Out of scope in a copy refuses before the copy is touched.
	if _, res := writeCall(t, s, work, copyReq, "out.txt", strp("x"), nil, nil); res.code == 0 {
		t.Fatal("copy out-of-scope not refused")
	}
}

func TestFileWriteGitGuard(t *testing.T) {
	work := t.TempDir()
	s := &Server{work: work, state: t.TempDir()}
	os.MkdirAll(filepath.Join(work, ".git", "hooks"), 0o755)
	jailed := Request{Tool: "file_write", Sandboxed: true, Write: []string{"."}}
	for _, rel := range []string{".git/config", ".git/hooks/pre-commit", "sub/.git/hooks/x"} {
		if _, res := writeCall(t, s, work, jailed, rel, strp("x"), nil, nil); res.code == 0 {
			t.Fatalf("git-guarded write %s not refused", rel)
		}
	}
	if _, res := writeCall(t, s, work, jailed, ".gitignore", strp("x\n"), nil, nil); res.code != 0 {
		t.Fatalf(".gitignore refused: %+v", res)
	}
}
