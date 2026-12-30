package daemon

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"zmora/internal/core"
	"zmora/internal/store"
)

// Views stored by an older version lack columns added since (v0.2.14's
// estimated): the upgrade backup's read-back must compare over the
// columns the stored views held, or it rejects every such log with
// "the views differ from the log" and the update crash-loops.
func TestRefoldAcceptsOlderViewSchema(t *testing.T) {
	db := filepath.Join(t.TempDir(), "zmora.db")
	st, err := store.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(core.ModelUsed{Tier: core.TierWorker, Model: "sonnet",
		Plan:  core.Plan{Provider: "claude", Billing: "metered"},
		Usage: core.Usage{TokensIn: 4200, CostUSD: 0.01, Estimated: true}, Error: "died"})
	ev := core.Event{TS: "2030-03-04T09:00:00Z", Profile: "ada", Type: core.EvModelUsed, Payload: payload}
	if _, err := st.Append(ev, nil); err != nil {
		t.Fatal(err)
	}
	st.Close()
	// The stored views as the older version left them: no estimated.
	raw, err := sql.Open("sqlite", "file:"+db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`ALTER TABLE model_calls DROP COLUMN estimated`); err != nil {
		t.Fatal(err)
	}
	raw.Close()
	if _, err := refold(db); err != nil {
		t.Fatalf("refold of older-schema views: %v", err)
	}
	// And the rebuilt views carry the new column, derived from the log.
	st, err = store.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	rows, err := st.Costs()
	if err != nil || len(rows) != 1 || rows[0].EstimatedCalls != 1 {
		t.Fatalf("cost rows after refold %+v err %v", rows, err)
	}
}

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
