package node

// Remove these migration tests before the first public release.

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/keywire/go/state/sqlitestore"
)

func TestLegacyState(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "node.db")+"?_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	_, err = db.Exec(`CREATE TABLE entities(collection TEXT,id TEXT,version INTEGER,data BLOB,deleted INTEGER,PRIMARY KEY(collection,id)); CREATE TABLE meta(key TEXT,value ANY); CREATE TABLE collections(name TEXT); CREATE TABLE outcomes(id TEXT);`)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 2001 {
		if _, err = db.Exec(`INSERT INTO entities VALUES('sessions',?,1,?,0)`, fmt.Sprint(i), []byte{10, 1, 'x'}); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []string{"live/x", "gone", "deleted"} {
		deleted := 0
		if c == "deleted" {
			deleted = 1
			c = "sessions"
		}
		if _, err = db.Exec(`INSERT INTO entities VALUES(?, 'x',1,?,?)`, c, []byte{1}, deleted); err != nil {
			t.Fatal(err)
		}
	}
	durable, err := sqlitestore.Open(ctx, db, sqlitestore.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = durable.Close() }()
	cols := []state.Collection{{Name: "sessions", Mode: state.Owned, Storage: state.Persistent, Access: state.Members}, {Name: "live/", Prefix: true, Mode: state.Owned, Storage: state.Live, Access: state.Members}}
	srv, err := state.Open(ctx, state.Options{Store: durable, Collections: cols})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Close() }()
	// A later batch fails after the first has committed. Source tables must
	// survive and a retry after fixing the offending row must finish.
	if _, err := db.Exec(`INSERT INTO entities VALUES('sessions','zzzz',1,?,0)`, make([]byte, state.DefaultLimits().MaxValue+1)); err != nil {
		t.Fatal(err)
	}
	if err := migrateLegacyState(ctx, db, srv, cols); err == nil {
		t.Fatal("oversized legacy row accepted")
	}
	var copied int
	if err := db.QueryRow(`SELECT count(*) FROM keywire_state_rows`).Scan(&copied); err != nil || copied == 0 || copied >= 2001 {
		t.Fatalf("first batch: rows=%d err=%v", copied, err)
	}
	if _, err := db.Exec(`DELETE FROM entities WHERE id='zzzz'`); err != nil {
		t.Fatal(err)
	}
	if err := migrateLegacyState(ctx, db, srv, cols); err != nil {
		t.Fatal(err)
	}
	if err := srv.Update(ctx, func(tx state.Tx) error {
		data, ok, err := tx.Get("sessions", "0")
		if err != nil || !ok || string(data) != string([]byte{10, 1, 'x'}) {
			t.Fatalf("migrated data: found=%v err=%v", ok, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := db.QueryRow(`SELECT count(*) FROM keywire_state_rows`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 2001 {
		t.Fatalf("rows=%d", count)
	}
	if err := db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE name IN ('entities','collections','outcomes','meta')`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatal("legacy tables remain")
	}
	if err := migrateLegacyState(ctx, db, srv, cols); err != nil {
		t.Fatal(err)
	}
}
