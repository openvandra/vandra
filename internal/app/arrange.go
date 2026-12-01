package app

import (
	"errors"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	// maxArranged bounds the places one arrangement sets; maxRank a place.
	maxArranged = 1000
	maxRank     = 1_000_000
)

// arrangeSessions places sessions as the user dragged them: pinned or not,
// and where in their list. A session gone meanwhile is left out.
func (a *App) arrangeSessions(tx state.Tx, peer keywire.Peer, m *apppb.ArrangeSessions) error {
	if !device(peer) {
		return forbidden()
	}
	if len(m.GetSessions()) > maxArranged {
		return invalid("at most 1000 sessions are arranged at once")
	}
	for _, p := range m.GetSessions() {
		if !validID(p.GetSessionId()) {
			return invalid("session id must be 26 lowercase base32 characters")
		}
		if p.GetRank() < 0 || p.GetRank() > maxRank {
			return invalid("a rank is from 0 to 1000000")
		}
	}
	for _, p := range m.GetSessions() {
		s, err := loadSession(tx, p.GetSessionId())
		if isNotFound(err) {
			continue
		}
		if err != nil {
			return err
		}
		if s.GetPinned() == p.GetPinned() && s.GetRank() == p.GetRank() {
			continue
		}
		s.Pinned, s.Rank = p.GetPinned(), p.GetRank()
		if err := saveSession(tx, s); err != nil {
			return err
		}
	}
	return nil
}

// arrangeProjects places projects as the user dragged them. A directory
// listed for its sessions alone is added, to keep its place; one that is
// not a directory now has none to keep, and is left out.
func (a *App) arrangeProjects(tx state.Tx, peer keywire.Peer, m *apppb.ArrangeProjects) error {
	if !device(peer) {
		return forbidden()
	}
	if len(m.GetProjects()) > maxArranged {
		return invalid("at most 1000 projects are arranged at once")
	}
	for _, p := range m.GetProjects() {
		if p.GetRank() < 0 || p.GetRank() > maxRank {
			return invalid("a rank is from 0 to 1000000")
		}
		if !cleanAbs(p.GetPath()) {
			return invalid("path must be an absolute, clean path")
		}
	}
	added := false
	for _, p := range m.GetProjects() {
		// Kept as listed, removed; or by real path, added.
		b, ok, err := tx.Get(projects, p.GetPath())
		if err == nil && !ok {
			b, ok, err = tx.Get(projects, projectKey(p.GetPath(), false))
		}
		if err != nil {
			return err
		}
		if !ok {
			if p.GetRank() == 0 {
				continue
			}
			key, err := writeProject(tx, p.GetPath(), false)
			var refused *state.Rejection
			if errors.As(err, &refused) {
				continue
			}
			if err != nil {
				return err
			}
			if b, _, err = tx.Get(projects, key); err != nil {
				return err
			}
			a.noteProject(key, false)
			added = true
		}
		row := &apppb.Project{}
		if err := proto.Unmarshal(b, row); err != nil {
			return err
		}
		if row.GetRank() == p.GetRank() {
			continue
		}
		row.Rank = p.GetRank()
		if b, err = proto.Marshal(row); err != nil {
			return err
		}
		if err := tx.Put(projects, row.GetPath(), b); err != nil {
			return err
		}
	}
	if added {
		a.pokeProjects()
	}
	return nil
}
