package app

import (
	"context"
	"slices"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// A build of 2026-12-05 listed Claude's models by their concrete ids and
// rewrote the aliases sessions and defaults had saved, as "opus", to them,
// as "claude-opus-5-5". A model is again what the agent's own picker
// names, so that "opus" stays its latest Opus. revertConcreteIDs undoes
// that rewrite once the agent lists its models: what this Node keeps under
// the id exactly one listed row resolves to, and no row lists as its own,
// names that row again. Only what runs on the agent's own sign-in, or one
// of its accounts, is, as another provider's ids, an Exit's included, are
// its own. What it reverts no longer names such an id, so a second run
// writes nothing.
func (a *App) revertConcreteIDs(ctx context.Context, agent string, list []*apppb.Model) error {
	ids, listed := concreteIDs(list)
	if len(ids) == 0 {
		return nil
	}
	if err := a.revertSessionIDs(ctx, agent, ids, listed); err != nil {
		return err
	}
	if err := a.srv.Update(ctx, func(tx state.Tx) error {
		d, err := loadChildDefaults(tx, childDefaults, childDefaultsID)
		if err != nil {
			return err
		}
		if changed, err := revertDefaults(tx, d, agent, ids); err != nil || !changed {
			return err
		}
		// Later than any Node's, so that the Network takes it.
		d.ChangedMs = max(time.Now().UnixMilli(), d.GetChangedMs()+1)
		signal(a.childDefaultsChanged)
		return putMessage(tx, childDefaults, childDefaultsID, d)
	}); err != nil {
		return err
	}
	// At most a few hundred, each read again in its transaction.
	return a.correctPages(ctx, projectDefaults, func(tx state.Tx, path string, _ []byte) error {
		d, err := loadChildDefaults(tx, projectDefaults, path)
		if err != nil {
			return err
		}
		if changed, err := revertDefaults(tx, d, agent, ids); err != nil || !changed {
			return err
		}
		return putMessage(tx, projectDefaults, path, d)
	})
}

// revertConcreteIDsLater has revertConcreteIDs run outside the locks the
// offer loop holds, when agent's list changed.
func (a *App) revertConcreteIDsLater(ctx context.Context, agent string, list []*apppb.Model) {
	a.turns.Go(func() { _ = a.revertConcreteIDs(ctx, agent, list) })
}

// concreteIDs maps each concrete id one row of list resolves to, to that
// row's id, and says which ids are listed. An id two rows resolve to, or
// one listed as itself, names no single row and is left out.
func concreteIDs(list []*apppb.Model) (map[string]string, map[string]bool) {
	ids, listed, twice := map[string]string{}, map[string]bool{}, map[string]bool{}
	for _, m := range list {
		if m.GetId() == "" {
			continue
		}
		listed[m.GetId()] = true
		r := m.GetResolved()
		if r == "" || r == m.GetId() {
			continue
		}
		if _, ok := ids[r]; ok {
			twice[r] = true
		}
		ids[r] = m.GetId()
	}
	for r := range ids {
		if twice[r] || listed[r] {
			delete(ids, r)
		}
	}
	return ids, listed
}

// revertSessionIDs rewrites agent's sessions on its own sign-in, a page
// per transaction, re-reading each in it.
func (a *App) revertSessionIDs(ctx context.Context, agent string, ids map[string]string, listed map[string]bool) error {
	stale := func(s *apppb.Session) bool {
		if s.GetAgent() != agent {
			return false
		}
		_, concrete := ids[s.GetModel()]
		return concrete || s.GetCustomModel() && listed[s.GetModel()]
	}
	return a.correctPages(ctx, sessions, func(tx state.Tx, id string, data []byte) error {
		s := &apppb.Session{}
		if proto.Unmarshal(data, s) != nil || !stale(s) {
			return nil
		}
		s, err := loadSession(tx, id)
		if isNotFound(err) || err == nil && !stale(s) {
			return nil
		}
		if err != nil {
			return err
		}
		if own, err := ownSignIn(tx, s.GetProvider()); err != nil || !own {
			return err
		}
		if id, ok := ids[s.GetModel()]; ok {
			s.Model = id
		}
		s.CustomModel = !listed[s.GetModel()]
		return saveSession(tx, s)
	})
}

// correctPages reads collection a page at a time and has fix look at each
// row of it in one transaction.
func (a *App) correctPages(ctx context.Context, collection string, fix func(tx state.Tx, id string, data []byte) error) error {
	var after uint64
	for {
		page, err := a.srv.Read(ctx, collection, after, sessionPage, 4<<20)
		if err != nil {
			return err
		}
		if len(page.Rows) == 0 {
			return nil
		}
		after = page.Rows[len(page.Rows)-1].Version
		done := after >= page.Head
		rows := slices.DeleteFunc(page.Rows, func(r state.Row) bool { return r.Deleted })
		if len(rows) > 0 {
			if err := a.srv.Update(ctx, func(tx state.Tx) error {
				for _, r := range rows {
					if err := fix(tx, r.ID, r.Data); err != nil {
						return err
					}
				}
				return nil
			}); err != nil {
				return err
			}
		}
		if done {
			return nil
		}
	}
}

// ownSignIn says whether provider runs the agent on its own sign-in, as
// none does, or one of its accounts, which lists the agent's own models.
func ownSignIn(tx state.Tx, provider string) (bool, error) {
	if provider == "" {
		return true, nil
	}
	p, err := loadProvider(tx, provider)
	if isNotFound(err) {
		return false, nil
	}
	return err == nil && p.GetKind() == apppb.ProviderKind_PROVIDER_KIND_ACCOUNT, err
}

// revertDefaults rewrites d's rows for agent on its own sign-in that name
// one of ids, and says whether any did.
func revertDefaults(tx state.Tx, d *apppb.ChildDefaults, agent string, ids map[string]string) (bool, error) {
	changed := false
	for _, r := range d.GetAgents() {
		m := r.GetModel()
		if r.GetAgent() != agent {
			continue
		}
		if own, err := ownSignIn(tx, m.GetProvider()); err != nil || !own {
			if err != nil {
				return false, err
			}
			continue
		}
		if id, ok := ids[m.GetModel()]; ok {
			m.Model, changed = id, true
		}
	}
	return changed, nil
}
