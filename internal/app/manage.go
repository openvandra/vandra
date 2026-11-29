package app

import (
	"strings"
	"unicode"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

func (a *App) rename(tx state.Tx, m *apppb.RenameSession) error {
	title := m.GetTitle()
	if title == "" || len(title) > maxTitle || strings.TrimSpace(title) != title || strings.ContainsFunc(title, unicode.IsControl) {
		return invalid("a title is 1 to 200 bytes on one line, without spaces at either end")
	}
	s, err := loadSession(tx, m.GetSessionId())
	if err != nil {
		return err
	}
	s.Title = title
	return saveSession(tx, s)
}

func (a *App) archive(tx state.Tx, m *apppb.ArchiveSession) error {
	s, err := loadSession(tx, m.GetSessionId())
	if err != nil {
		return err
	}
	if s.GetState() != apppb.SessionState_SESSION_STATE_IDLE {
		return &state.Rejection{Code: "running", Message: "stop the running turn before archiving"}
	}
	return a.unlist(tx, s)
}

// unlist takes s, and the sessions it started that are at rest, out of
// the lists.
func (a *App) unlist(tx state.Tx, s *apppb.Session) error {
	s.Unlisted = true
	if err := saveSession(tx, s); err != nil {
		return err
	}
	a.releaseBridges(s.GetId(), true)
	started, err := a.descendants(tx, s)
	if err != nil {
		return err
	}
	for _, c := range started {
		if c.GetUnlisted() || c.GetState() != apppb.SessionState_SESSION_STATE_IDLE {
			continue
		}
		c.Unlisted = true
		if err := saveSession(tx, c); err != nil {
			return err
		}
		a.releaseBridges(c.GetId(), true)
	}
	return nil
}
