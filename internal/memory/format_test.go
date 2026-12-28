package memory

import (
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

// An index of another format says so in a way the host can tell, and does not ask
// a person to delete it.
func TestAnIndexOfAnotherFormat(t *testing.T) {
	path := filepath.Join(t.TempDir(), "memory.db")
	ix, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ix.Close()
	db, err := sql.Open("sqlite", path)
	if err == nil {
		_, err = db.Exec(`PRAGMA user_version=7`)
		db.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	_, err = Open(path)
	if !errors.Is(err, ErrFormat) || !strings.Contains(err.Error(), "(7; this version uses 1)") || strings.Contains(err.Error(), "delete") {
		t.Fatal(err)
	}
}
