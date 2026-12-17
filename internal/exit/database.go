package exit

import (
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"time"

	_ "modernc.org/sqlite"
)

// Database keeps an Exit's history and learned metadata. Grants remain separate.
// Only the current UTC hour and the preceding 24 hours are retained.
type Database struct{ db *sql.DB }

const hourlySchema = `
CREATE TABLE hourly (
 grant_id TEXT NOT NULL, utc_hour INTEGER NOT NULL, requests INTEGER NOT NULL,
 input INTEGER NOT NULL, output INTEGER NOT NULL, cache_read INTEGER NOT NULL,
 cache_write INTEGER NOT NULL, reasoning INTEGER NOT NULL,
 completed INTEGER NOT NULL, refused INTEGER NOT NULL, cancelled INTEGER NOT NULL,
 failed INTEGER NOT NULL, model_rejected INTEGER NOT NULL,
 PRIMARY KEY(grant_id,utc_hour)
) WITHOUT ROWID;
CREATE INDEX hourly_age ON hourly(utc_hour);
CREATE TABLE cleanup_pending (pending INTEGER PRIMARY KEY CHECK (pending=1));
PRAGMA user_version=2;
`

const databaseSchema = hourlySchema + `
CREATE TABLE model_windows (agent TEXT, provider TEXT, model TEXT, tokens INTEGER NOT NULL, PRIMARY KEY(agent,provider,model));
CREATE TABLE accounts (agent TEXT PRIMARY KEY, digest TEXT NOT NULL);
CREATE TABLE plan_limits (provider TEXT PRIMARY KEY, windows BLOB NOT NULL);

`

// OpenDatabase upgrades the history under a writer lock. Unknown versions are
// refused without deleting any data. Commits wait for durable WAL writes.
func OpenDatabase(path string) (*Database, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err = f.Close(); err != nil {
		return nil, err
	}
	// An earlier version may have left them readable by others; SQLite
	// gives a new journal the database's mode.
	for _, name := range []string{path, path + "-wal", path + "-shm"} {
		if err = os.Chmod(name, 0o600); err != nil && !os.IsNotExist(err) {
			return nil, err
		}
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
	hour := time.Now().Unix() / 3600
	switch version {
	case 0:
		_, err = tx.Exec(databaseSchema)
	case 1:
		if _, err = tx.Exec(hourlySchema); err == nil {
			_, err = tx.Exec(`INSERT INTO hourly
 SELECT grant_id,ended_ms/3600000,count(*),sum(input),sum(output),sum(cache_read),sum(cache_write),coalesce(sum(reasoning),0),
 sum(outcome='completed'),sum(outcome='refused'),sum(outcome='cancelled'),sum(outcome='failed'),sum(error_reason=?)
 FROM turns WHERE ended_ms/3600000 BETWEEN ? AND ? GROUP BY grant_id,ended_ms/3600000`, modelRejected, hour-24, hour)
		}
		if err == nil {
			_, err = tx.Exec(`DROP TABLE turns; INSERT INTO cleanup_pending VALUES(1)`)
		}
	case 2:
		_, err = tx.Exec(pruneHours, hour)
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
	var pending bool
	if err = db.QueryRow(`SELECT EXISTS(SELECT 1 FROM cleanup_pending)`).Scan(&pending); err != nil {
		return fail(err)
	}
	if pending {
		if _, err = db.Exec("VACUUM"); err != nil {
			return fail(err)
		}
		if err = finishCleanup(db); err != nil {
			return fail(err)
		}
	}
	return &Database{db: db}, nil
}
func (d *Database) Close() error { return d.db.Close() }

const pruneHours = `DELETE FROM hourly WHERE utc_hour < ?1-24 OR utc_hour > ?1`

func finishCleanup(db *sql.DB) error {
	var busy, frames, done int
	if err := db.QueryRow("PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &frames, &done); err != nil {
		return err
	}
	if busy != 0 {
		return fmt.Errorf("exit database cleanup busy")
	}
	_, err := db.Exec("DELETE FROM cleanup_pending")
	return err
}
