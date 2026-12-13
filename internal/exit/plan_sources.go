package exit

import (
	"database/sql"
	"errors"
	"strings"
)

// BindPlans invalidates observations whose account has changed, including
// across restarts. Home sign-ins and named providers refresh independently.
func (d *Database) BindPlans(home bool, sources map[string]string) error {
	if len(sources) > MaxEntries {
		return errors.New("too many Exit plan sources")
	}
	tx, err := d.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.Query(`SELECT provider FROM plan_sources UNION SELECT provider FROM plan_limits`)
	if err != nil {
		return err
	}
	var removed []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			break
		}
		if _, ok := sources[id]; !ok && strings.HasPrefix(id, "home:") == home {
			removed = append(removed, id)
		}
	}
	if err = errors.Join(err, rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, id := range removed {
		if _, err = tx.Exec("DELETE FROM plan_sources WHERE provider=?", id); err != nil {
			return err
		}
		if _, err = tx.Exec("DELETE FROM plan_limits WHERE provider=?", id); err != nil {
			return err
		}
	}
	for id, source := range sources {
		var previous string
		err = tx.QueryRow("SELECT source FROM plan_sources WHERE provider=?", id).Scan(&previous)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err == nil && previous == source {
			continue
		}
		if _, err = tx.Exec("DELETE FROM plan_limits WHERE provider=?", id); err != nil {
			return err
		}
		if _, err = tx.Exec("INSERT OR REPLACE INTO plan_sources(provider,source) VALUES (?,?)", id, source); err != nil {
			return err
		}
	}
	return tx.Commit()
}
