package app

import (
	"context"
	"log/slog"
	"maps"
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

// noteProject keeps whether path, a project added or removed, is a
// worktree of its own.
func (a *App) noteProject(path string, hidden bool) {
	for {
		old := a.ownProjects.Load()
		next := map[string]struct{}{}
		if old != nil {
			maps.Copy(next, *old)
		}
		if !hidden && worktreeCheckout(path) != "" {
			next[path] = struct{}{}
		} else {
			delete(next, path)
		}
		if a.ownProjects.CompareAndSwap(old, &next) {
			return
		}
	}
}

// worktreeCheckout is the main checkout of the worktree dir, if it is one.
func worktreeCheckout(dir string) string {
	if c := checkoutOf(dir); c != "" {
		return c
	}
	return agentCheckoutOf(dir)
}

func (a *App) pokeProjects() {
	select {
	case a.projectsPoke <- struct{}{}:
	default:
	}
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
	for {
		select {
		case <-ctx.Done():
			return
		case <-a.projectsPoke:
		}
		if err := a.replaceSessions(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("sessions not placed again", "error", err)
		}
	}
}

// replaceSessions gives each session the project its directory is in now,
// where that changed.
func (a *App) replaceSessions(ctx context.Context) error {
	type moved struct{ id, cwd, checkout string }
	var move []moved
	places := map[string]string{}
	err := a.eachEntity(ctx, sessions, func(b []byte) {
		s := &apppb.Session{}
		if proto.Unmarshal(b, s) != nil || s.GetScratch() || s.GetCwd() == "" {
			return
		}
		c, ok := places[s.GetCwd()]
		if !ok {
			c, _ = a.place(s.GetCwd())
			places[s.GetCwd()] = c
		}
		// A removed worktree keeps the checkout it had.
		if c != s.GetCheckout() && (c != "" || dirExists(s.GetCwd())) {
			move = append(move, moved{s.GetId(), s.GetCwd(), c})
		}
	})
	if err != nil || len(move) == 0 {
		return err
	}
	err = a.srv.Update(ctx, func(tx state.Tx) error {
		for _, m := range move {
			s, err := loadSession(tx, m.id)
			if err != nil {
				if isNotFound(err) {
					continue
				}
				return err
			}
			if s.GetCwd() != m.cwd {
				continue
			}
			s.Checkout, s.Branch = m.checkout, ""
			if m.checkout != "" {
				s.Branch = branchOf(m.cwd)
			}
			if err := saveSession(tx, s); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		a.pokeHistory()
	}
	return err
}
