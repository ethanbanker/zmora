// Package store keeps the append-only event log and the views derived from it.
package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"zmora/internal/core"

	_ "modernc.org/sqlite"
)

const logSchema = `
CREATE TABLE IF NOT EXISTS events(
  seq INTEGER PRIMARY KEY AUTOINCREMENT,
  ts TEXT NOT NULL,
  profile TEXT NOT NULL,
  task_id TEXT,
  type TEXT NOT NULL,
  v INTEGER NOT NULL DEFAULT 1,
  payload TEXT NOT NULL CHECK(json_valid(payload))
);
CREATE INDEX IF NOT EXISTS events_task ON events(task_id, seq);
CREATE TRIGGER IF NOT EXISTS events_no_update BEFORE UPDATE ON events
  BEGIN SELECT RAISE(ABORT, 'event log is append-only'); END;
`

// Views hold nothing that cannot be recomputed from events.
const viewSchema = `
CREATE TABLE IF NOT EXISTS tasks(
  id TEXT PRIMARY KEY, parent_id TEXT, profile TEXT, goal TEXT, brief TEXT,
  tier TEXT, lifetime TEXT, playbook TEXT, scope TEXT, output TEXT,
  verification TEXT, capabilities TEXT, budget TEXT,
  state TEXT, reason TEXT, detail TEXT, steps INTEGER, refusals INTEGER,
  cost_usd REAL, tokens_in INTEGER, tokens_out INTEGER,
  created_at TEXT, updated_at TEXT, result_summary TEXT, evidence TEXT, artifacts TEXT,
  run_tier TEXT, tier_reason TEXT, escalations INTEGER, partial TEXT
);
CREATE TABLE IF NOT EXISTS model_calls(
  id TEXT PRIMARY KEY, task_id TEXT, step INTEGER, attempt INTEGER,
  tier TEXT, model TEXT, state TEXT, duplicate INTEGER,
  tokens_in INTEGER, tokens_out INTEGER, cost_usd REAL, latency_ms INTEGER, error TEXT,
  ts TEXT, profile TEXT, provider TEXT, billing TEXT, max_tokens INTEGER, temperature REAL,
  reserved_usd REAL, fallback_from TEXT, calls INTEGER NOT NULL DEFAULT 1,
  estimated INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS calls_task ON model_calls(task_id);
`

const dropViews = `DROP TABLE IF EXISTS tasks; DROP TABLE IF EXISTS model_calls;`

var ViewTables = []string{"tasks", "model_calls"}

type Store struct{ db *sql.DB }

func Open(path string) (*Store, error) {
	// synchronous=FULL: in WAL mode NORMAL can lose the last commits on power loss.
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)&_pragma=busy_timeout(5000)&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(logSchema + viewSchema); err != nil {
		db.Close()
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	// A view table made by an older version lacks columns added since;
	// CREATE TABLE IF NOT EXISTS does not add them, and the inserts and
	// sums that name them would fail until the next rebuild.
	if err := addMissingColumns(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	return &Store{db}, nil
}

// viewColumns lists the columns each view table has now.
func viewColumns(db *sql.DB) (map[string][]string, error) {
	out := map[string][]string{}
	for _, table := range ViewTables {
		rows, err := db.Query(`SELECT name FROM pragma_table_info(?)`, table)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var c string
			if err := rows.Scan(&c); err != nil {
				rows.Close()
				return nil, err
			}
			out[table] = append(out[table], c)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}
	return out, nil
}

// ViewColumns lists the columns each view table has now, as stored.
func (s *Store) ViewColumns() (map[string][]string, error) { return viewColumns(s.db) }

func addMissingColumns(db *sql.DB) error {
	have, err := viewColumns(db)
	if err != nil {
		return err
	}
	// The columns a view may gain after a table was made, with the
	// definition a fresh table would have.
	added := map[string]map[string]string{
		"model_calls": {"estimated": "INTEGER NOT NULL DEFAULT 0"},
	}
	for table, cols := range added {
		for col, def := range cols {
			found := false
			for _, c := range have[table] {
				found = found || c == col
			}
			if !found && len(have[table]) > 0 {
				if _, err := db.Exec(`ALTER TABLE ` + table + ` ADD COLUMN ` + col + ` ` + def); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// Peek opens a log only to read it. Nothing in the file changes, also not its tables.
func Peek(path string) (*Store, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return &Store{db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

// Kind is one type of event in the log, with the highest format of it and where
// it first appears.
type Kind struct {
	Type  string
	V     int
	First int64
}

func (s *Store) Kinds() ([]Kind, error) {
	rows, err := s.db.Query(`SELECT type, MAX(v), MIN(seq) FROM events GROUP BY type ORDER BY MIN(seq)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Kind
	for rows.Next() {
		var k Kind
		if err := rows.Scan(&k.Type, &k.V, &k.First); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// Snapshot copies the log and the views as they are now into a new file. The
// daemon may be running and writing.
func Snapshot(from, to string) error {
	if _, err := os.Stat(from); err != nil {
		return err
	}
	db, err := sql.Open("sqlite", "file:"+from+"?mode=ro&_pragma=busy_timeout(15000)")
	if err != nil {
		return err
	}
	defer db.Close()
	_, err = db.Exec("VACUUM INTO ?", to)
	return err
}

// Append commits an event and its view changes in one transaction. task is nil
// for system events.
func (s *Store) Append(ev core.Event, task *core.Task) (int64, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`INSERT INTO events(ts,profile,task_id,type,payload) VALUES(?,?,NULLIF(?,''),?,?)`,
		ev.TS, ev.Profile, ev.TaskID, ev.Type, string(ev.Payload))
	if err != nil {
		return 0, err
	}
	if ev.Seq, err = res.LastInsertId(); err != nil {
		return 0, err
	}
	if task != nil {
		err = project(tx, ev, *task)
	} else {
		err = projectUse(tx, ev)
	}
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return ev.Seq, nil
}

// Rebuild throws the views away, folds the whole log, and writes them again. see,
// if given, gets every event with the task after it.
func (s *Store) Rebuild(see func(core.Event, core.Task)) (map[string]core.Task, error) {
	if see == nil {
		see = func(core.Event, core.Task) {}
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(dropViews + viewSchema); err != nil {
		return nil, err
	}
	tasks := map[string]core.Task{}
	const page = 2000 // the log can be larger than memory should be
	for after, n := int64(0), page; n == page; {
		rows, err := tx.Query(`SELECT seq,ts,profile,COALESCE(task_id,''),type,payload FROM events WHERE seq>? ORDER BY seq LIMIT ?`, after, page)
		if err != nil {
			return nil, err
		}
		evs, err := scan(rows)
		if err != nil {
			return nil, err
		}
		n = len(evs)
		for _, ev := range evs {
			after = ev.Seq
			if ev.TaskID == "" {
				if err := projectUse(tx, ev); err != nil {
					return nil, err
				}
				see(ev, core.Task{})
				continue
			}
			t, err := core.Replay(tasks[ev.TaskID], ev)
			if err != nil {
				return nil, fmt.Errorf("log is inconsistent at seq %d: %w", ev.Seq, err)
			}
			tasks[ev.TaskID] = t
			if err := project(tx, ev, t); err != nil {
				return nil, err
			}
			see(ev, t)
		}
	}
	return tasks, tx.Commit()
}

func js(v any) string { b, _ := json.Marshal(v); return string(b) }

// projectUse counts a model call that belongs to no task.
func projectUse(tx *sql.Tx, ev core.Event) error {
	if ev.Type != core.EvModelUsed {
		return nil
	}
	var p core.ModelUsed
	if err := json.Unmarshal(ev.Payload, &p); err != nil {
		return err
	}
	state := "ok"
	if p.Error != "" {
		state = "failed"
	}
	_, err := tx.Exec(`INSERT INTO model_calls VALUES(?,'',0,1,?,?,?,0,?,?,?,?,?,?,?,?,?,?,?,?,?,1,?)`,
		fmt.Sprintf("use/%d", ev.Seq), core.NormalizeTier(p.Tier), p.Model, state, p.Usage.TokensIn, p.Usage.TokensOut, p.Usage.CostUSD, p.Usage.LatencyMS, p.Error,
		ev.TS, ev.Profile, p.Provider, p.Billing, p.MaxTokens, p.Temperature, p.ReservedUSD, p.FallbackFrom, p.Usage.Estimated)
	return err
}

// project writes the view rows affected by ev, given the task after ev.
func project(tx *sql.Tx, ev core.Event, t core.Task) error {
	var summary, evidence, artifacts string
	if t.Result != nil {
		summary, evidence, artifacts = t.Result.Summary, string(t.Result.Evidence), js(t.Result.Artifacts)
	}
	sp := t.Spec
	if _, err := tx.Exec(`INSERT OR REPLACE INTO tasks VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		t.ID, sp.ParentID, t.Profile, sp.Goal, sp.Brief, sp.Tier, sp.Lifetime, sp.Playbook, js(sp.Scope), sp.Output,
		sp.Verification, js(sp.Capabilities), js(sp.Budget),
		t.State, t.Reason, t.Detail, core.StepCount(t), t.Refusals,
		t.Usage.CostUSD, t.Usage.TokensIn, t.Usage.TokensOut,
		t.CreatedAt, t.UpdatedAt, summary, evidence, artifacts,
		t.Tier, t.TierReason, t.Escalations, js(t.Partial)); err != nil {
		return err
	}
	id := func(step, attempt int) string { return fmt.Sprintf("%s/%d/%d", t.ID, step, attempt) }
	switch ev.Type {
	case core.EvTaskCompacted:
		var p core.Compacted
		if err := json.Unmarshal(ev.Payload, &p); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM model_calls WHERE task_id=?`, t.ID); err != nil {
			return err
		}
		for i, c := range p.Calls {
			if _, err := tx.Exec(`INSERT INTO model_calls VALUES(?,?,0,0,?,?,?,0,?,?,?,?,'',?,?,?,?,0,NULL,?,'',?,?)`,
				fmt.Sprintf("%s/sum/%d", t.ID, i), t.ID, core.NormalizeTier(c.Tier), c.Model, c.State, c.TokensIn, c.TokensOut, c.CostUSD, c.LatencyMS,
				c.TS, ev.Profile, c.Provider, c.Billing, c.ReservedUSD, c.Calls, c.EstimatedCalls); err != nil {
				return err
			}
		}
		return nil
	case core.EvModelRequested:
		var p core.ModelRequested
		if err := json.Unmarshal(ev.Payload, &p); err != nil {
			return err
		}
		if p.Duplicate {
			// The earlier request was cut off; what it cost is unknown.
			if _, err := tx.Exec(`UPDATE model_calls SET state='interrupted' WHERE id=?`, id(p.Step, p.Attempt-1)); err != nil {
				return err
			}
		}
		_, err := tx.Exec(`INSERT INTO model_calls VALUES(?,?,?,?,?,?,'open',?,0,0,0,0,'',?,?,?,?,?,?,?,?,1,0)`,
			id(p.Step, p.Attempt), t.ID, p.Step, p.Attempt, core.NormalizeTier(p.Tier), p.Model, p.Duplicate,
			ev.TS, ev.Profile, p.Provider, p.Billing, p.MaxTokens, p.Temperature, p.ReservedUSD, p.FallbackFrom)
		return err
	case core.EvAsideRequested:
		var p core.AsideRequested
		if err := json.Unmarshal(ev.Payload, &p); err != nil {
			return err
		}
		if p.Attempt > 1 { // if the one before was cut off, what it cost is unknown
			if _, err := tx.Exec(`UPDATE model_calls SET state='interrupted' WHERE id=? AND state='open'`, asideID(t.ID, p.Key, p.Attempt-1)); err != nil {
				return err
			}
		}
		_, err := tx.Exec(`INSERT INTO model_calls VALUES(?,?,0,?,?,?,'open',?,0,0,0,0,'',?,?,?,?,?,?,?,?,1,0)`,
			asideID(t.ID, p.Key, p.Attempt), t.ID, p.Attempt, core.NormalizeTier(p.Tier), p.Model, false,
			ev.TS, ev.Profile, p.Provider, p.Billing, p.MaxTokens, p.Temperature, p.ReservedUSD, p.FallbackFrom)
		return err
	case core.EvAsideAnswered:
		var p core.AsideAnswered
		if err := json.Unmarshal(ev.Payload, &p); err != nil {
			return err
		}
		state := "ok"
		if p.Error != "" {
			state = "failed"
		}
		_, err := tx.Exec(`UPDATE model_calls SET state=?, error=?, model=CASE WHEN ?='' THEN model ELSE ? END, tokens_in=?, tokens_out=?, cost_usd=?, latency_ms=?, estimated=? WHERE id=?`,
			state, p.Error, p.Model, p.Model, p.Usage.TokensIn, p.Usage.TokensOut, p.Usage.CostUSD, p.Usage.LatencyMS, p.Usage.Estimated, asideID(t.ID, p.Key, p.Attempt))
		return err
	case core.EvModelResponded:
		var p core.ModelResponded
		if err := json.Unmarshal(ev.Payload, &p); err != nil {
			return err
		}
		_, err := tx.Exec(`UPDATE model_calls SET state='ok', model=?, tokens_in=?, tokens_out=?, cost_usd=?, latency_ms=?, estimated=? WHERE id=?`,
			p.Model, p.Usage.TokensIn, p.Usage.TokensOut, p.Usage.CostUSD, p.Usage.LatencyMS, p.Usage.Estimated, id(p.Step, p.Attempt))
		return err
	case core.EvModelFailed:
		var p core.ModelFailed
		if err := json.Unmarshal(ev.Payload, &p); err != nil {
			return err
		}
		_, err := tx.Exec(`UPDATE model_calls SET state='failed', error=?, tokens_in=?, tokens_out=?, cost_usd=?, latency_ms=?, estimated=? WHERE id=?`,
			p.Error, p.Usage.TokensIn, p.Usage.TokensOut, p.Usage.CostUSD, p.Usage.LatencyMS, p.Usage.Estimated, id(p.Step, p.Attempt))
		return err
	}
	return nil
}

func asideID(task, key string, attempt int) string {
	return fmt.Sprintf("%s/%s/%d", task, key, attempt)
}

// Events returns events after seq, oldest first; taskID "" means all, limit 0
// means no limit.
func (s *Store) Events(taskID string, after int64, limit int) ([]core.Event, error) {
	q, args := `SELECT seq,ts,profile,COALESCE(task_id,''),type,payload FROM events WHERE seq>?`, []any{after}
	if taskID != "" {
		q, args = q+` AND task_id=?`, append(args, taskID)
	}
	q += ` ORDER BY seq`
	if limit > 0 {
		q, args = q+` LIMIT ?`, append(args, limit)
	}
	return s.query(q, args...)
}

// EventsOfProfile returns events after seq, oldest first; profile "" means all.
func (s *Store) EventsOfProfile(profile string, after int64, limit int) ([]core.Event, error) {
	q, args := `SELECT seq,ts,profile,COALESCE(task_id,''),type,payload FROM events WHERE seq>?`, []any{after}
	if profile != "" {
		q, args = q+` AND profile=?`, append(args, profile)
	}
	q += ` ORDER BY seq`
	if limit > 0 {
		q, args = q+` LIMIT ?`, append(args, limit)
	}
	return s.query(q, args...)
}

func (s *Store) query(q string, args ...any) ([]core.Event, error) {
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	return scan(rows)
}

func scan(rows *sql.Rows) ([]core.Event, error) {
	defer rows.Close()
	out := []core.Event{}
	for rows.Next() {
		var ev core.Event
		var p string
		if err := rows.Scan(&ev.Seq, &ev.TS, &ev.Profile, &ev.TaskID, &ev.Type, &p); err != nil {
			return nil, err
		}
		ev.Payload = json.RawMessage(p)
		out = append(out, ev)
	}
	return out, rows.Err()
}

// OfType returns all events of a type, oldest first.
func (s *Store) OfType(typ string) ([]core.Event, error) {
	return s.query(`SELECT seq,ts,profile,COALESCE(task_id,''),type,payload FROM events WHERE type=? ORDER BY seq`, typ)
}

// Last returns a person's latest event of a type.
func (s *Store) Last(typ, profile string) (core.Event, bool, error) {
	evs, err := s.query(`SELECT seq,ts,profile,COALESCE(task_id,''),type,payload FROM events WHERE type=? AND profile=? ORDER BY seq DESC LIMIT 1`, typ, profile)
	if err != nil || len(evs) == 0 {
		return core.Event{}, false, err
	}
	return evs[0], true, nil
}

// Spent is what a person's metered calls cost today: on one provider, on
// one tier or, with "", on all. A call whose cost is not known, because it is still running or was
// cut off, counts with the most it can cost.
func (s *Store) Spent(profile, provider, tier string) (usd float64, err error) {
	err = s.db.QueryRow(`SELECT COALESCE(sum(CASE WHEN state IN ('open','interrupted') THEN reserved_usd ELSE cost_usd END),0)
		FROM model_calls WHERE billing='metered' AND profile=? AND (?='' OR provider=?) AND (?='' OR tier=?) AND date(ts,'localtime')=date('now','localtime')`,
		profile, provider, provider, tier, tier).Scan(&usd)
	return usd, err
}

// SpentEstimated says whether today's metered sum includes a call whose
// usage was estimated, so aggregates built on Spent can say so instead
// of reading as exact money.
func (s *Store) SpentEstimated(profile string) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT COALESCE(sum(estimated),0) FROM model_calls
		WHERE billing='metered' AND profile=? AND date(ts,'localtime')=date('now','localtime')`,
		profile).Scan(&n)
	return n > 0, err
}

// SpentOnFallbacks is what a person's calls that went to a fallback cost today.
func (s *Store) SpentOnFallbacks(profile string) (usd float64, err error) {
	err = s.db.QueryRow(`SELECT COALESCE(sum(CASE WHEN state IN ('open','interrupted') THEN reserved_usd ELSE cost_usd END),0)
		FROM model_calls WHERE billing='metered' AND profile=? AND COALESCE(fallback_from,'')!='' AND date(ts,'localtime')=date('now','localtime')`,
		profile).Scan(&usd)
	return usd, err
}

// Speed is how fast a model has been here lately.
type Speed struct {
	Provider, Model string
	PerSecond       float64 // tokens written, with the wait for the first one
}

// Speeds are measured on the answers of the last 30 days. Short ones say little about
// writing, and one or two could be chance.
func (s *Store) Speeds() ([]Speed, error) {
	rows, err := s.db.Query(`SELECT provider,model,sum(tokens_out)*1000.0/sum(latency_ms) FROM model_calls
		WHERE state='ok' AND tokens_out>=100 AND latency_ms>0 AND calls=1 AND ts>? GROUP BY 1,2 HAVING count(*)>=3`,
		time.Now().UTC().Add(-30*24*time.Hour).Format(time.RFC3339Nano))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Speed
	for rows.Next() {
		var x Speed
		if err := rows.Scan(&x.Provider, &x.Model, &x.PerSecond); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// CostRow is usage added up by day, profile, tier and model. CostUSD is at list
// price; only metered calls are billed.
type CostRow struct {
	Day       string  `json:"day"`
	Profile   string  `json:"profile"`
	Tier      string  `json:"tier"`
	Model     string  `json:"model"`
	Billing   string  `json:"billing"`
	Provider  string  `json:"provider,omitempty"`
	Calls     int     `json:"calls"`
	TokensIn  int     `json:"tokens_in"`
	TokensOut int     `json:"tokens_out"`
	CostUSD   float64 `json:"cost_usd"`
	// EstimatedCalls is how many of these calls had estimated (not
	// measured) usage; any total including them is not exact.
	EstimatedCalls int `json:"estimated_calls,omitempty"`
}

func (s *Store) Costs() ([]CostRow, error) {
	rows, err := s.db.Query(`SELECT date(ts,'localtime'),profile,tier,model,billing,provider,sum(calls),sum(tokens_in),sum(tokens_out),sum(cost_usd),sum(estimated)
		FROM model_calls GROUP BY 1,2,3,4,5,6 ORDER BY 1,2,3,4,5,6`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CostRow{}
	for rows.Next() {
		var c CostRow
		if err := rows.Scan(&c.Day, &c.Profile, &c.Tier, &c.Model, &c.Billing, &c.Provider, &c.Calls, &c.TokensIn, &c.TokensOut, &c.CostUSD, &c.EstimatedCalls); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// TokensByTask gives each task's tokens on models with the billing free, and on others.
func (s *Store) TokensByTask(free string) (map[string][2]int, error) {
	rows, err := s.db.Query(`SELECT task_id, sum(CASE WHEN billing=?1 THEN tokens_in+tokens_out ELSE 0 END), sum(CASE WHEN billing=?1 THEN 0 ELSE tokens_in+tokens_out END) FROM model_calls GROUP BY task_id`, free)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][2]int{}
	for rows.Next() {
		var id string
		var n [2]int
		if err := rows.Scan(&id, &n[0], &n[1]); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}

// TaskCalls is what one task's calls came to, by kind of model.
type TaskCalls struct {
	Task, Tier, State, Billing string
	TokensIn, TokensOut        int
	CostUSD                    float64
	EstimatedCalls             int // calls whose usage was estimated, not measured
}

func (s *Store) TaskCalls() ([]TaskCalls, error) {
	rows, err := s.db.Query(`SELECT task_id,tier,state,COALESCE(billing,''),sum(tokens_in),sum(tokens_out),sum(cost_usd),sum(estimated) FROM model_calls GROUP BY 1,2,3,4`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TaskCalls
	for rows.Next() {
		var c TaskCalls
		if err := rows.Scan(&c.Task, &c.Tier, &c.State, &c.Billing, &c.TokensIn, &c.TokensOut, &c.CostUSD, &c.EstimatedCalls); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// LastOf returns the newest event of a type.
func (s *Store) LastOf(typ string) (*core.Event, error) {
	var ev core.Event
	var p string
	err := s.db.QueryRow(`SELECT seq,ts,profile,COALESCE(task_id,''),type,payload FROM events WHERE type=? ORDER BY seq DESC LIMIT 1`, typ).
		Scan(&ev.Seq, &ev.TS, &ev.Profile, &ev.TaskID, &ev.Type, &p)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	ev.Payload = json.RawMessage(p)
	return &ev, err
}

// DumpViews renders every view row, for comparing before and after a rebuild.
func (s *Store) DumpViews() (string, error) { return s.DumpViewsOnly(nil) }

// DumpViewsOnly renders view rows over only the given columns per table
// (all of them when only is nil). A rebuild after a version change may
// legitimately gain columns the stored views never had — comparing over
// the columns the stored views actually held is what says whether the
// log and the views agree; the new columns are derived from the log by
// the rebuild itself. Tier columns are folded to the names in force for
// the same reason: views stored before the tier rename (worker, local,
// light) and views refolded after it (orchestrator, helpers, small)
// hold the same tiers under different names, and that migration must
// not read as "the views differ from the log" — it blocked the
// before-upgrade backup, and with it the update itself.
func (s *Store) DumpViewsOnly(only map[string][]string) (string, error) {
	var b strings.Builder
	for _, table := range ViewTables {
		sel := "*"
		if cols := only[table]; only != nil && len(cols) > 0 {
			sel = strings.Join(cols, ",")
		}
		rows, err := s.db.Query(`SELECT ` + sel + ` FROM ` + table + ` ORDER BY id`)
		if err != nil {
			return "", err
		}
		cols, _ := rows.Columns()
		for rows.Next() {
			vals, ptrs := make([]any, len(cols)), make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				rows.Close()
				return "", err
			}
			fmt.Fprintf(&b, "%s", table)
			for i, c := range cols {
				v := vals[i]
				if c == "tier" || c == "run_tier" {
					if name, ok := v.(string); ok {
						v = core.NormalizeTier(name)
					}
				}
				fmt.Fprintf(&b, " %s=%q", c, fmt.Sprint(v))
			}
			b.WriteByte('\n')
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return "", err
		}
	}
	return b.String(), nil
}
