package node

// Remove this conversion before the first public release.

import (
	"context"
	"database/sql"
)

// renumberStateSchema renumbers the State's tables of a Node from before
// keywire's first release: its sqlitestore wrote them as schema 2, which
// that release, with the same tables, numbers 1 and alone opens.
func renumberStateSchema(ctx context.Context, db *sql.DB) error {
	var exists int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type='table' AND name='keywire_state_info'`).Scan(&exists); err != nil || exists == 0 {
		return err
	}
	_, err := db.ExecContext(ctx, `UPDATE keywire_state_info SET schema = 1 WHERE one = 1 AND schema = 2`)
	return err
}
