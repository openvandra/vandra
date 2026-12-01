package app

import (
	"os"
	"time"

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

// arrangeSessions changes only the fields the user intended to change. A session gone meanwhile is left out.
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
		if p.Pinned != nil && s.GetPinned() != p.GetPinned() {
			s.Pinned, s.Rank = p.GetPinned(), 0
		}
		if p.Rank != nil {
			s.Rank = p.GetRank()
		}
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
	count, err := countProjects(tx)
	if err != nil {
		return err
	}
	planned := make(map[string]*apppb.Project)
	added := false
	for _, p := range m.GetProjects() {
		key := p.GetPath()
		b, ok, err := tx.Get(projects, key)
		if err != nil {
			return err
		}
		if !ok {
			key = projectKey(key, false)
			b, ok, err = tx.Get(projects, key)
			if err != nil {
				return err
			}
		}
		row := planned[key]
		if row == nil {
			row = &apppb.Project{}
			if ok {
				if err := proto.Unmarshal(b, row); err != nil {
					return err
				}
			} else {
				if p.GetRank() == 0 {
					continue
				}
				if st, err := os.Stat(p.GetPath()); err != nil || !st.IsDir() {
					continue
				}
				if len(key) > maxProjectPath {
					return invalid("a project's path must be at most 256 bytes")
				}
				if count >= maxProjects {
					return &state.Rejection{Code: "limit", Message: "a Node keeps at most 200 projects"}
				}
				row = &apppb.Project{Path: key, AddedMs: time.Now().UnixMilli()}
				count++
				added = true
			}
		}
		row.Rank = p.GetRank()
		planned[key] = row
	}
	// No writes or ownership changes until the entire batch is valid.
	for _, row := range planned {
		b, err := proto.Marshal(row)
		if err != nil {
			return err
		}
		if err := tx.Put(projects, row.GetPath(), b); err != nil {
			return err
		}
	}
	if added {
		if err := setProjectCount(tx, count); err != nil {
			return err
		}
		// The worker reads persisted rows, waiting for this transaction to end.
		a.pokeProjects()
	}
	return nil
}
