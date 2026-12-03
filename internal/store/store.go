// Package store owns the SQLite state database: schema, migrations,
// site/run/job access. WAL mode, busy_timeout, single writer —
// SQLite allows one writer; all writes funnel through *Store.
package store

import (
	"context"
	"database/sql"
	"fmt"

	_ "modernc.org/sqlite" // registers the "sqlite" database/sql driver
)

const schemaVersion = 7

const schemaV1 = `
CREATE TABLE IF NOT EXISTS sites (
  id           INTEGER PRIMARY KEY,
  key          TEXT NOT NULL UNIQUE,
  url          TEXT NOT NULL,
  label        TEXT NOT NULL DEFAULT '',
  schedule     TEXT NOT NULL DEFAULT '',
  keep_last    INTEGER NOT NULL DEFAULT 100,
  max_age_days INTEGER NOT NULL DEFAULT 56,
  created_at   TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS runs (
  id              INTEGER PRIMARY KEY,
  site_id         INTEGER NOT NULL REFERENCES sites(id) ON DELETE CASCADE,
  engine          TEXT NOT NULL DEFAULT 'cdp',
  trigger         TEXT NOT NULL DEFAULT 'cli',
  status          TEXT NOT NULL DEFAULT 'ok',
  error           TEXT NOT NULL DEFAULT '',
  started_at      TEXT NOT NULL,
  finished_at     TEXT NOT NULL,
  browser_version TEXT NOT NULL DEFAULT '',
  ttfb_ms REAL, fcp_ms REAL, lcp_ms REAL, cls REAL, tbt_ms REAL,
  request_count   INTEGER NOT NULL DEFAULT 0,
  page_bytes      INTEGER NOT NULL DEFAULT 0,
  http_protocol   TEXT NOT NULL DEFAULT '',
  detail_json     TEXT NOT NULL DEFAULT '{}'
);
CREATE INDEX IF NOT EXISTS idx_runs_site ON runs(site_id, started_at DESC);
CREATE TABLE IF NOT EXISTS jobs (
  id          INTEGER PRIMARY KEY,
  kind        TEXT NOT NULL,
  site_id     INTEGER REFERENCES sites(id) ON DELETE CASCADE,
  state       TEXT NOT NULL,
  detail      TEXT NOT NULL DEFAULT '',
  queued_at   TEXT NOT NULL,
  started_at  TEXT,
  finished_at TEXT
);`

// Store wraps the single write connection.
type Store struct {
	db *sql.DB
}

// Open opens (creating + migrating) the state db at path.
func Open(ctx context.Context, path string) (*Store, error) {
	dsn := fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)", path)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // one writer
	s := &Store{db: db}
	if err := s.migrate(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

// Close closes the underlying connection.
func (s *Store) Close() error { return s.db.Close() }

// migrations is the ordered, additive migration chain — each entry runs
// when the db's user_version is below the entry's version. Never edit or
// reorder shipped entries; append the next version at the end.
var migrations = []struct {
	version int
	sql     string
	errMsg  string
}{
	{1, schemaV1, "schema v1"},
	{2, `ALTER TABLE jobs ADD COLUMN run_id INTEGER`, "schema v2"},
	{3, `ALTER TABLE jobs ADD COLUMN deep INTEGER NOT NULL DEFAULT 0`, "schema v3"},
	{4, `ALTER TABLE sites ADD COLUMN deep INTEGER NOT NULL DEFAULT 0`, "schema v4"},
	{5, `ALTER TABLE sites ADD COLUMN only TEXT NOT NULL DEFAULT ''`, "schema v5"},
	{6, `ALTER TABLE jobs ADD COLUMN "only" TEXT NOT NULL DEFAULT ''`, "migrate v6 jobs.only"},
	{7, `ALTER TABLE jobs ADD COLUMN page TEXT NOT NULL DEFAULT ''`, "schema v7"},
}

func (s *Store) migrate(ctx context.Context) error {
	var v int
	if err := s.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&v); err != nil {
		return fmt.Errorf("read user_version: %w", err)
	}
	if v > schemaVersion {
		return fmt.Errorf("state db schema v%d newer than binary supports (v%d) — upgrade wvf", v, schemaVersion)
	}
	for _, m := range migrations {
		if v < m.version {
			if _, err := s.db.ExecContext(ctx, m.sql); err != nil {
				return fmt.Errorf("%s: %w", m.errMsg, err)
			}
		}
	}
	// #nosec G201 -- schemaVersion is a compile-time const; PRAGMA can't bind.
	if _, err := s.db.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version=%d", schemaVersion)); err != nil { // nosemgrep -- const schemaVersion; PRAGMA can't take bind params
		return fmt.Errorf("stamp user_version: %w", err)
	}
	return nil
}
