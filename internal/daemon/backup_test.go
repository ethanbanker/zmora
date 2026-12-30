package daemon

import (
	"os"
	"path/filepath"
	"testing"
)

// Both kinds of the daemon's own backups are pruned to the keep count;
// anything else in the folder is left alone.
func TestPruneBackupsKeepsNewestOfEachKind(t *testing.T) {
	dir := t.TempDir()
	names := []string{
		"zmora-20261201-000000.tgz", "zmora-20261202-000000.tgz", "zmora-20261203-000000.tgz",
		"zmora-20261201-000000-before-upgrade.tgz", "zmora-20261202-000000-before-upgrade.tgz",
		"zmora-20261203-000000-before-upgrade.tgz", "keep-me.tgz", "zmora-notes.txt",
	}
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := pruneBackups(dir, 2); err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		_, err := os.Stat(filepath.Join(dir, n))
		gone := n == "zmora-20261201-000000.tgz" || n == "zmora-20261201-000000-before-upgrade.tgz"
		if gone == (err == nil) {
			t.Errorf("%s: exists=%v, want gone=%v", n, err == nil, gone)
		}
	}
}
