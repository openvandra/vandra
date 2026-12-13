package exit

import (
	"database/sql"
	"fmt"
	"net/url"
	"os"

	_ "modernc.org/sqlite"
)

// Database keeps an Exit's history and learned metadata. Grants remain separate.
// History retains at most 200,000 turns and 90 days; metadata retains at most
// 256 model windows, 64 account digests and 256 plan rows.
type Database struct{ db *sql.DB }

const databaseSchema = `
CREATE TABLE turns (
 id INTEGER PRIMARY KEY, started_ms INTEGER NOT NULL, ended_ms INTEGER NOT NULL,
 duration_ms INTEGER NOT NULL, grant_id TEXT NOT NULL, grant_label TEXT NOT NULL,
 caller TEXT NOT NULL, agent TEXT NOT NULL, provider TEXT NOT NULL, provider_kind INTEGER NOT NULL,
 model TEXT NOT NULL, outcome TEXT NOT NULL, stop_reason INTEGER NOT NULL,
 error_kind INTEGER NOT NULL, error_reason INTEGER NOT NULL,
 input INTEGER NOT NULL, output INTEGER NOT NULL, cache_read INTEGER NOT NULL,
 cache_write INTEGER NOT NULL, reasoning INTEGER, context_window INTEGER NOT NULL
);
CREATE INDEX turns_ended ON turns(ended_ms);
CREATE TABLE model_windows (agent TEXT, provider TEXT, model TEXT, tokens INTEGER NOT NULL, PRIMARY KEY(agent,provider,model));
CREATE TABLE accounts (agent TEXT PRIMARY KEY, digest TEXT NOT NULL);
CREATE TABLE plan_limits (provider TEXT PRIMARY KEY, windows BLOB NOT NULL);
PRAGMA user_version = 1;
`

// OpenDatabase creates or opens version 1. Unknown versions are
// refused without deleting any data. Commits wait for durable WAL writes.
func OpenDatabase(path string) (*Database, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err = f.Close(); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", "file:"+url.PathEscape(path)+"?_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)&_pragma=busy_timeout(10000)&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	fail := func(err error) (*Database, error) { _ = db.Close(); return nil, err }
	tx, err := db.Begin()
	if err != nil {
		return fail(err)
	}
	defer func() { _ = tx.Rollback() }()
	var version int
	if err = tx.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		_ = tx.Rollback()
		return fail(err)
	}
	switch version {
	case 0:
		_, err = tx.Exec(databaseSchema)
	case 1:
	default:
		err = fmt.Errorf("unsupported Exit database version %d", version)
	}
	if err != nil {
		_ = tx.Rollback()
		return fail(err)
	}
	if _, err = tx.Exec(`CREATE TABLE IF NOT EXISTS plan_sources (provider TEXT PRIMARY KEY, source TEXT NOT NULL)`); err != nil {
		_ = tx.Rollback()
		return fail(err)
	}
	if err = tx.Commit(); err != nil {
		return fail(err)
	}
	return &Database{db: db}, nil
}
func (d *Database) Close() error { return d.db.Close() }
