package app

import (
	"cmp"
	"context"
	"errors"
	"log/slog"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

// One compact entry per session during startup. Keep full rows in the store.
type parentRow struct {
	parent  string
	target  string
	depth   uint32
	stored  bool
	corrupt bool
	repair  bool
	done    bool
}

func (a *App) readParentRow(tx state.Tx, s *apppb.Session, importing bool) (*parentRow, error) {
	parent, err := a.parentOf(tx, s.Id)
	if errors.Is(err, errInvalidParent) {
		// Never fall back to a projection when an authoritative edge is corrupt.
		return &parentRow{corrupt: true, repair: true, done: true}, nil
	}
	if err != nil {
		return nil, err
	}
	r := &parentRow{parent: parent, stored: parent != "", depth: s.Depth, repair: parent != s.Parent}
	if importing && !r.stored {
		r.parent = s.Parent
	}
	if r.parent == "" {
		if s.Parent != "" {
			r.depth = 0
		}
		r.done = true
	} else if p, here, err := a.sessionOn(r.parent); err == nil && here {
		r.target = p.Session.String()
	}
	return r, nil
}

// Resolve each path once, iteratively. Drop every edge inside a legacy
// cycle, preserving branches that enter it and all original session rows.
func resolveParents(rows map[string]*parentRow) {
	for _, start := range rows {
		if start.done {
			continue
		}
		var path []*parentRow
		seen := map[*parentRow]int{}
		for r := start; !r.done; {
			if i, ok := seen[r]; ok {
				for _, bad := range path[i:] {
					bad.target = ""
				}
				break
			}
			seen[r] = len(path)
			path = append(path, r)
			if rows[r.target] == nil {
				r.target = ""
				break
			}
			r = rows[r.target]
		}
		for i := len(path) - 1; i >= 0; i-- {
			r := path[i]
			var depth uint32
			if r.target != "" {
				depth = childDepth(rows[r.target].depth)
			}
			r.repair = r.repair || r.depth != depth || r.target == ""
			r.depth, r.done = depth, true
		}
	}
}

// Import is idempotent until the marker commits. After that, even an
// absent edge is authoritative. A stale Session.parent cannot revive it.
func (a *App) restoreParents(ctx context.Context, rows map[string]*parentRow, importing bool) error {
	resolveParents(rows)
	for id, r := range rows {
		if r.repair {
			if err := a.srv.Update(ctx, func(tx state.Tx) error {
				s, err := loadSession(tx, id)
				if err != nil {
					return err
				}
				if r.target == "" {
					// Keep a stale projection written by an older binary for audit.
					rejected := []byte(cmp.Or(r.parent, s.Parent))
					if r.corrupt {
						rejected, _, err = tx.Get(sessionEdges, parentKey(id))
						if err != nil {
							return err
						}
					}
					if err := tx.Put(edgeState, "rejected/"+id, rejected); err != nil {
						return err
					}
					if r.stored || r.corrupt {
						if err := a.writeParent(tx, id, ""); err != nil {
							return err
						}
					}
				} else if !r.stored {
					if err := a.writeParent(tx, id, r.parent); err != nil {
						return err
					}
				} else if s.Parent != "" && s.Parent != r.parent {
					// An older binary pointed the projection elsewhere. The
					// edge wins; keep the projection for audit.
					if err := tx.Put(edgeState, "rejected/"+id, []byte(s.Parent)); err != nil {
						return err
					}
				}
				parent := ""
				if r.target != "" {
					parent = r.parent
				}
				if parent == s.Parent && r.depth == s.Depth {
					return nil
				}
				s.Parent, s.Depth = parent, r.depth
				return saveSession(tx, s)
			}); err != nil {
				return err
			}
			if r.target == "" {
				slog.Warn("discarded invalid session parent", "session", id)
			}
		}
		if r.target != "" {
			a.children.note(r.parent, id)
		}
	}
	if !importing {
		return nil
	}
	return a.srv.Update(ctx, func(tx state.Tx) error { return tx.Put(edgeState, "imported", []byte{1}) })
}
