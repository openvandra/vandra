package node

// Remove this migration before the first public release.

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/openvandra/keywire/go/state"
)

// Old epochs and command outcomes belong to the replaced protocol. Only
// application rows survive; a fresh epoch makes clients fetch them again.
func migrateLegacyState(ctx context.Context, db *sql.DB, srv *state.State, collections []state.Collection) error {
	var exists int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type='table' AND name='entities'`).Scan(&exists); err != nil || exists == 0 {
		return err
	}
	type row struct {
		collection, id string
		data           []byte
	}
	limits := state.DefaultLimits()
	var collection, id string
	first := true
	for {
		rows, err := db.QueryContext(ctx, `SELECT collection,id,data FROM entities WHERE deleted=0 AND (? OR (collection,id)>(?,?)) ORDER BY collection,id LIMIT 2000`, first, collection, id)
		if err != nil {
			return err
		}
		batch := make([]row, 0, 2000)
		size, scanned := 0, 0
		for rows.Next() {
			var r row
			if err = rows.Scan(&r.collection, &r.id, &r.data); err != nil {
				break
			}
			if !legacyPersistent(r.collection, collections) {
				collection, id, first = r.collection, r.id, false
				scanned++
				continue
			}
			n := len(r.id) + len(r.data)
			if n > limits.TxBytes || len(r.data) > limits.MaxValue {
				err = fmt.Errorf("node: legacy row exceeds state limits")
				break
			}
			if size+n > limits.TxBytes {
				break
			}
			batch = append(batch, r)
			size += n
			collection, id, first = r.collection, r.id, false
			scanned++
		}
		readErr := rows.Err()
		closeErr := rows.Close()
		if err != nil {
			return err
		}
		if readErr != nil {
			return readErr
		}
		if closeErr != nil {
			return closeErr
		}
		if len(batch) > 0 {
			if err := srv.Update(ctx, func(tx state.Tx) error {
				for _, r := range batch {
					if err := tx.Put(r.collection, r.id, r.data); err != nil {
						return err
					}
				}
				return nil
			}); err != nil {
				return fmt.Errorf("node: migrating legacy state: %w", err)
			}
		}
		if scanned == 0 {
			break
		}
	}
	// Copy commits precede this atomic cleanup. An interruption leaves the
	// source intact and replaying the same ids is safe before serving.
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, table := range []string{"entities", "collections", "outcomes", "meta"} {
		if _, err := tx.ExecContext(ctx, `DROP TABLE IF EXISTS `+table); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func legacyPersistent(name string, collections []state.Collection) bool {
	best := -1
	persistent := false
	for _, c := range collections {
		if name != c.Name && (!c.Prefix || !strings.HasPrefix(name, c.Name)) {
			continue
		}
		specificity := len(c.Name) * 2
		if !c.Prefix {
			specificity++
		}
		if specificity > best {
			best = specificity
			persistent = c.Storage == state.Persistent
		}
	}
	return persistent
}
