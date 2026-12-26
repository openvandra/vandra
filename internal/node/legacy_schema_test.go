package node

// Remove this conversion test before the first public release.

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/openvandra/keywire/go/state/sqlitestore"
)

func TestRenumberStateSchema(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "node.db")+"?_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	// A new database has nothing to renumber.
	if err := renumberStateSchema(ctx, db); err != nil {
		t.Fatal(err)
	}
	store, err := sqlitestore.Open(ctx, db, sqlitestore.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	// The tables as the release before wrote them: the same, numbered 2.
	if _, err := db.Exec(`UPDATE keywire_state_info SET schema = 2`); err != nil {
		t.Fatal(err)
	}
	if store, err := sqlitestore.Open(ctx, db, sqlitestore.Options{}); err == nil {
		_ = store.Close()
		t.Fatal("sqlitestore opened schema 2; the conversion is no longer needed")
	}
	if err := renumberStateSchema(ctx, db); err != nil {
		t.Fatal(err)
	}
	store, err = sqlitestore.Open(ctx, db, sqlitestore.Options{})
	if err != nil {
		t.Fatal(err)
	}
	_ = store.Close()
	// A schema neither knows stays refused.
	if _, err := db.Exec(`UPDATE keywire_state_info SET schema = 3`); err != nil {
		t.Fatal(err)
	}
	if err := renumberStateSchema(ctx, db); err != nil {
		t.Fatal(err)
	}
	if store, err := sqlitestore.Open(ctx, db, sqlitestore.Options{}); err == nil {
		_ = store.Close()
		t.Fatal("sqlitestore opened an unknown schema")
	}
}
