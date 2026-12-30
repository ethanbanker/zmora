package store

import (
	"errors"
	"fmt"

	"zmora/internal/core"
)

// CallSums adds up a task's model calls by day and by what the cost report shows.
func (s *Store) CallSums(taskID string) ([]core.CallSum, error) {
	rows, err := s.db.Query(`SELECT min(ts),tier,model,COALESCE(provider,''),COALESCE(billing,''),state,sum(calls),sum(tokens_in),sum(tokens_out),sum(cost_usd),sum(latency_ms),COALESCE(sum(reserved_usd),0),sum(estimated)
		FROM model_calls WHERE task_id=? GROUP BY date(ts,'localtime'),tier,model,provider,billing,state ORDER BY 1,2,3,4,5,6`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []core.CallSum
	for rows.Next() {
		var c core.CallSum
		if err := rows.Scan(&c.TS, &c.Tier, &c.Model, &c.Provider, &c.Billing, &c.State, &c.Calls, &c.TokensIn, &c.TokensOut, &c.CostUSD, &c.LatencyMS, &c.ReservedUSD, &c.EstimatedCalls); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// Swap is one task's events and the event that takes their place.
type Swap struct {
	Event  core.Event // Seq is that of the task's first event
	Task   core.Task
	Events int // how many there have to be, or nothing is changed
}

// Compact puts summaries in place of tasks' own events and drops the given events
// that belong to no task, all in one transaction. The caller has archived them.
func (s *Store) Compact(swaps []Swap, drop []int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, w := range swaps {
		res, err := tx.Exec(`DELETE FROM events WHERE task_id=?`, w.Event.TaskID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); int(n) != w.Events {
			return fmt.Errorf("task %s has %d events, %d were archived", w.Event.TaskID, n, w.Events)
		}
		if _, err := tx.Exec(`INSERT INTO events(seq,ts,profile,task_id,type,payload) VALUES(?,?,?,?,?,?)`,
			w.Event.Seq, w.Event.TS, w.Event.Profile, w.Event.TaskID, w.Event.Type, string(w.Event.Payload)); err != nil {
			return err
		}
		if err := project(tx, w.Event, w.Task); err != nil {
			return err
		}
	}
	for _, seq := range drop {
		res, err := tx.Exec(`DELETE FROM events WHERE seq=? AND task_id IS NULL`, seq)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return errors.New("an event to drop is not there or belongs to a task")
		}
	}
	return tx.Commit()
}

// Shrink gives back disk space if at least a tenth of the file is empty.
func (s *Store) Shrink() error {
	var pages, free int64
	if err := s.db.QueryRow(`SELECT (SELECT page_count FROM pragma_page_count),(SELECT freelist_count FROM pragma_freelist_count)`).Scan(&pages, &free); err != nil {
		return err
	}
	if free*10 >= pages {
		if _, err := s.db.Exec(`VACUUM`); err != nil {
			return err
		}
	}
	_, err := s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	return err
}

// Old returns the events of some types that are older than a time.
func (s *Store) Old(typ, before string) ([]core.Event, error) {
	return s.query(`SELECT seq,ts,profile,COALESCE(task_id,''),type,payload FROM events WHERE type=? AND ts<? AND task_id IS NULL ORDER BY seq`, typ, before)
}

// Has reports whether an event is still in the log.
func (s *Store) Has(seq int64) (ok bool, err error) {
	err = s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM events WHERE seq=?)`, seq).Scan(&ok)
	return ok, err
}
