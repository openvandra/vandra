// Package sqlitedb opens every SQLite database of the Node in one way: one
// writer whose transactions take the write lock as they begin, and a pool
// of readers that run beside it and see only committed state.
package sqlitedb

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"

	_ "modernc.org/sqlite" // registers "sqlite"
)

// DB is one database file.
type DB struct {
	// W is the one connection that writes.
	W *sql.DB
	// R reads.
	R *sql.DB
}

func (d *DB) Close() error { return errors.Join(d.R.Close(), d.W.Close()) }

// OpenCache opens the database at path of what can be read again from
// elsewhere: a commit does not wait for the disk, and a database of
// another version is thrown away and made anew from schema. version is
// above 0, which is that of a new file.
func OpenCache(path, schema string, version int) (*DB, error) {
	d, err := open(path, "OFF")
	if err != nil {
		return nil, err
	}
	var v int
	if err := d.W.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		_ = d.Close()
		return nil, fmt.Errorf("sqlitedb: open %s: %w", path, err)
	}
	if v == version {
		return d, nil
	}
	if err := d.Close(); err != nil {
		return nil, err
	}
	for _, p := range []string{path, path + "-wal", path + "-shm"} {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	if d, err = open(path, "OFF"); err != nil {
		return nil, err
	}
	if _, err := d.W.Exec(schema + fmt.Sprintf(`; PRAGMA user_version = %d`, version)); err != nil {
		_ = d.Close()
		return nil, fmt.Errorf("sqlitedb: make %s: %w", path, err)
	}
	return d, nil
}

func open(path, synchronous string) (*DB, error) {
	if err := PrivateFile(path); err != nil {
		return nil, err
	}
	dsn := func(extra string) string {
		return "file:" + url.PathEscape(path) +
			"?_pragma=journal_mode(WAL)&_pragma=synchronous(" + synchronous + ")&_pragma=busy_timeout(10000)" + extra
	}
	w, err := sql.Open("sqlite", dsn("&_txlock=immediate"))
	if err != nil {
		return nil, err
	}
	w.SetMaxOpenConns(1)
	r, err := sql.Open("sqlite", dsn("&_pragma=query_only(1)"))
	if err != nil {
		_ = w.Close()
		return nil, err
	}
	return &DB{W: w, R: r}, nil
}
