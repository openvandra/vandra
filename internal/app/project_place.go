package app

import (
	"context"
	"log/slog"
	"path/filepath"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// A worktree added as a project is a project of its own: what runs in it
// is placed there, not with its repository's main checkout.

// ownProject says whether dir is a worktree added as a project.
func (a *App) ownProject(dir string) bool {
	own := a.ownProjects.Load()
	if own == nil || len(*own) == 0 {
		return false
	}
	_, ok := (*own)[filepath.Clean(dir)]
	if !ok {
		_, ok = (*own)[realDir(dir)]
	}
	return ok
}

// ownProjectIn reads project ownership from the same transaction as its consumer.
func ownProjectIn(tx state.Tx, dir string) (bool, error) {
	for _, path := range []string{filepath.Clean(dir), realDir(dir)} {
		b, ok, err := tx.Get(projects, path)
		if err != nil {
			return false, err
		}
		if !ok {
			continue
		}
		p := &apppb.Project{}
		if err := proto.Unmarshal(b, p); err != nil {
			return false, err
		}
		if !p.GetHidden() {
			return true, nil
		}
	}
	return false, nil
}

// placeIn is placement for writes; the ownership cache is only for readers.
func (a *App) placeIn(tx state.Tx, dir string) (checkout string, home bool, err error) {
	checkout = worktreeCheckout(dir)
	if checkout != "" {
		own, e := ownProjectIn(tx, dir)
		if e != nil {
			return "", false, e
		}
		if own {
			checkout = ""
		}
	}
	return checkout, a.Home != "" && filepath.Clean(dir) == a.Home, nil
}

// worktreeCheckout is the main checkout of the worktree dir, if it is one.
func worktreeCheckout(dir string) string {
	if c := checkoutOf(dir); c != "" {
		return c
	}
	return agentCheckoutOf(dir)
}

// placeProjects learns which projects are worktrees of their own, then
// places the sessions again as they now are.
func (a *App) placeProjects(ctx context.Context) error {
	own := map[string]struct{}{}
	err := a.eachEntity(ctx, projects, func(b []byte) {
		p := &apppb.Project{}
		if proto.Unmarshal(b, p) == nil && !p.GetHidden() && worktreeCheckout(p.GetPath()) != "" {
			own[p.GetPath()] = struct{}{}
		}
	})
	if err != nil {
		return err
	}
	a.ownProjects.Store(&own)
	return a.replaceSessions(ctx)
}

// projectsLoop places the sessions again as projects are added or
// removed, until ctx ends.
func (a *App) projectsLoop(ctx context.Context) {
	sub, err := a.srv.Watch(ctx, projects, nil)
	if err != nil {
		slog.Warn("projects not followed", "error", err)
		return
	}
	defer func() { _ = sub.Close() }()
	for {
		if _, err := sub.Next(ctx); err != nil {
			return
		}
		if err := a.placeProjects(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("sessions not placed again", "error", err)
		}
	}
}

// replaceSessions gives each session the project its directory is in now,
// where that changed.
func (a *App) replaceSessions(ctx context.Context) error {
	var after uint64
	changed := false
	for {
		page, err := a.srv.Read(ctx, sessions, after, sessionPage, 4<<20)
		if err != nil {
			return err
		}
		if len(page.Rows) == 0 {
			break
		}
		err = a.srv.Update(ctx, func(tx state.Tx) error {
			for _, row := range page.Rows {
				if row.Deleted {
					continue
				}
				s, err := loadSession(tx, row.ID)
				if isNotFound(err) {
					continue
				}
				if err != nil {
					return err
				}
				if s.GetScratch() || s.GetCwd() == "" {
					continue
				}
				checkout, _, err := a.placeIn(tx, s.GetCwd())
				if err != nil {
					return err
				}
				// A removed worktree keeps the checkout it had.
				if checkout == s.GetCheckout() || (checkout == "" && !dirExists(s.GetCwd())) {
					continue
				}
				s.Checkout, s.Branch = checkout, ""
				if checkout != "" {
					s.Branch = branchOf(s.GetCwd())
				}
				if err := saveSession(tx, s); err != nil {
					return err
				}
				changed = true
			}
			return nil
		})
		if err != nil {
			return err
		}
		after = page.Rows[len(page.Rows)-1].Version
		if after >= page.Head {
			break
		}
	}
	if changed {
		a.pokeHistory()
	}
	return nil
}
