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
