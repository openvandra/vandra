package app

import (
	"context"
	"slices"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// maxAliases bounds the other names an agent gives one model.
const maxAliases = 16

// Sessions and defaults saved before an agent's models were listed by id
// name them by its picker's aliases, as Claude Code's "opus". Once the
// agent lists its models, correctAliases rewrites what this Node keeps
// under one of them to the id the alias names on this Node, once: what is
// corrected no longer names an alias. Only what runs on the agent's own
// sign-in, or one of its accounts, is, as another provider's ids are its
// own. The aliases are never used
// to translate what a turn asks for, nor at an Exit, which only ever
// compares ids.
func (a *App) correctAliases(ctx context.Context, agent string, list []*apppb.Model) error {
	ids, listed := aliasIDs(list)
	if len(ids) == 0 {
		return nil
	}
	if err := a.correctSessionAliases(ctx, agent, ids, listed); err != nil {
		return err
	}
	if err := a.srv.Update(ctx, func(tx state.Tx) error {
		d, err := loadChildDefaults(tx, childDefaults, childDefaultsID)
		if err != nil {
			return err
		}
		if changed, err := correctDefaults(tx, d, agent, ids); err != nil || !changed {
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
		if changed, err := correctDefaults(tx, d, agent, ids); err != nil || !changed {
			return err
		}
		return putMessage(tx, projectDefaults, path, d)
	})
}

// correctAliasesLater has correctAliases run outside the locks the offer
// loop holds, when agent's list changed.
func (a *App) correctAliasesLater(ctx context.Context, agent string, list []*apppb.Model) {
	a.turns.Go(func() { _ = a.correctAliases(ctx, agent, list) })
}

// aliasIDs maps each alias in list to its model's id, and says which ids
// are listed.
func aliasIDs(list []*apppb.Model) (map[string]string, map[string]bool) {
	ids, listed := map[string]string{}, map[string]bool{}
	for _, m := range list {
		if m.GetId() == "" {
			continue
		}
		listed[m.GetId()] = true
		for _, alias := range m.GetAliases() {
			if alias != "" && alias != m.GetId() {
				ids[alias] = m.GetId()
			}
		}
	}
	// An alias that is itself a listed id names that model, not another.
	for alias := range ids {
		if listed[alias] {
			delete(ids, alias)
		}
	}
	return ids, listed
}

// correctSessionAliases rewrites agent's sessions on its own sign-in, a
// page per transaction, re-reading each in it.
func (a *App) correctSessionAliases(ctx context.Context, agent string, ids map[string]string, listed map[string]bool) error {
	stale := func(s *apppb.Session) bool {
		if s.GetAgent() != agent {
			return false
		}
		_, alias := ids[s.GetModel()]
		return alias || s.GetCustomModel() && listed[s.GetModel()]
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

// correctDefaults rewrites d's rows for agent on its own sign-in that name
// an alias, and says whether any did.
func correctDefaults(tx state.Tx, d *apppb.ChildDefaults, agent string, ids map[string]string) (bool, error) {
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

// withoutAliases is list with no model's aliases, for those outside this
// Node, as an Exit's: an alias means what it does only here.
func withoutAliases(list []*apppb.Model) []*apppb.Model {
	if !slices.ContainsFunc(list, func(m *apppb.Model) bool { return len(m.GetAliases()) > 0 }) {
		return list
	}
	out := make([]*apppb.Model, len(list))
	for i, m := range list {
		if len(m.GetAliases()) > 0 {
			m = proto.CloneOf(m)
			m.Aliases = nil
		}
		out[i] = m
	}
	return out
}
