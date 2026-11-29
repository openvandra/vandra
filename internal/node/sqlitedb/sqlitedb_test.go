package sqlitedb

import (
	"path/filepath"
	"testing"
)

func count(t *testing.T, d *DB) int {
	t.Helper()
	var n int
	if err := d.R.QueryRow(`SELECT count(*) FROM t`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestCacheOfAnotherVersionIsMadeAnew(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cache.db")
	d, err := OpenCache(path, `CREATE TABLE t (x)`, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.W.Exec(`INSERT INTO t VALUES (1)`); err != nil {
		t.Fatal(err)
	}
	_ = d.Close()

	if d, err = OpenCache(path, `CREATE TABLE t (x)`, 1); err != nil {
		t.Fatal(err)
	}
	if n := count(t, d); n != 1 {
		t.Fatalf("same version lost its rows: %d", n)
	}
	_ = d.Close()

	if d, err = OpenCache(path, `CREATE TABLE t (x, y)`, 2); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	if n := count(t, d); n != 0 {
		t.Fatalf("another version kept %d rows", n)
	}
}
