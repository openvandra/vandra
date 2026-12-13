package exit

import (
	"database/sql"
	"errors"
	"time"

	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func (d *Database) saveWindows(windows map[windowKey]int64, accounts map[string]string) error {
	tx, err := d.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for agent, digest := range accounts {
		var old string
		err := tx.QueryRow(`SELECT digest FROM accounts WHERE agent=?`, agent).Scan(&old)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err == nil && old != digest {
			if _, err = tx.Exec(`DELETE FROM plan_limits WHERE provider=?`, "home:"+agent); err != nil {
				return err
			}
		}
	}
	if _, err = tx.Exec(`DELETE FROM model_windows; DELETE FROM accounts`); err != nil {
		return err
	}
	for k, n := range windows {
		if _, err = tx.Exec(`INSERT INTO model_windows VALUES (?,?,?,?)`, k.agent, k.provider, k.model, n); err != nil {
			return err
		}
	}
	for agent, digest := range accounts {
		if _, err = tx.Exec(`INSERT INTO accounts VALUES (?,?)`, agent, digest); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SavePlan stores only the current bounded plan windows, never bridge content.
func (d *Database) SavePlan(row *apppb.ProviderLimits) error {
	if len(row.GetWindows()) > 8 {
		return errors.New("too many Exit plan windows")
	}
	clean := &apppb.ProviderLimits{Provider: row.GetProvider()}
	for _, w := range row.GetWindows() {
		clean.Windows = append(clean.Windows, &apppb.LimitWindow{Id: w.GetId(), Kind: w.GetKind(), Label: w.GetLabel(), Group: PlanGroupID(w), UsedFraction: w.UsedFraction, ResetsAtMs: w.GetResetsAtMs(), Status: w.GetStatus(), ObservedAtMs: w.GetObservedAtMs(), Agent: w.GetAgent()})
	}
	b, err := proto.Marshal(clean)
	if err != nil {
		return err
	}
	tx, err := d.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err = tx.Exec(`INSERT INTO plan_limits(provider,windows) VALUES (?,?) ON CONFLICT(provider) DO UPDATE SET windows=excluded.windows`, row.Provider, b); err != nil {
		return err
	}
	if _, err = tx.Exec(`DELETE FROM plan_limits WHERE rowid IN (SELECT rowid FROM plan_limits ORDER BY rowid DESC LIMIT -1 OFFSET 256)`); err != nil {
		return err
	}
	return tx.Commit()
}

// Plans discards reset windows on every read, including after a restart.
func (d *Database) Plans(ids []string) ([]*apppb.ProviderLimits, error) {
	var out []*apppb.ProviderLimits
	for _, id := range ids {
		var b []byte
		err := d.db.QueryRow(`SELECT windows FROM plan_limits WHERE provider=?`, id).Scan(&b)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		row := &apppb.ProviderLimits{}
		if err = proto.Unmarshal(b, row); err != nil {
			return nil, err
		}
		fresh := row.Windows[:0]
		for _, w := range row.Windows {
			if w.GetResetsAtMs() == 0 || w.GetResetsAtMs() > time.Now().UnixMilli() {
				fresh = append(fresh, w)
			}
		}
		if len(fresh) != len(row.Windows) {
			row.Windows = fresh
			if len(fresh) == 0 {
				_, err = d.db.Exec(`DELETE FROM plan_limits WHERE provider=?`, id)
			} else {
				err = d.SavePlan(row)
			}
			if err != nil {
				return nil, err
			}
		}
		row.Windows = fresh
		if len(fresh) > 0 {
			out = append(out, row)
		}
	}
	return out, nil
}
