package app

import (
	"strings"
	"unicode"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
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
	s.Title, s.Named = title, true
	if err := saveSession(tx, s); err != nil {
		return err
	}
	return syncPastTitle(tx, s)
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
	if err := a.unlistOnly(tx, s); err != nil {
		return err
	}
	started, err := a.descendants(tx, s)
	if err != nil {
		return err
	}
	for _, c := range started {
		if c.GetUnlisted() || c.GetState() != apppb.SessionState_SESSION_STATE_IDLE {
			continue
		}
		if err := a.unlistOnly(tx, c); err != nil {
			return err
		}
	}
	return nil
}

// unlistOnly takes s out of the lists, and none it started.
func (a *App) unlistOnly(tx state.Tx, s *apppb.Session) error {
	listed := !s.GetUnlisted()
	s.Unlisted = true
	if err := saveSession(tx, s); err != nil {
		return err
	}
	if listed {
		if err := sessionArchived(tx, s); err != nil {
			return err
		}
	}
	if err := syncPastTitle(tx, s); err != nil {
		return err
	}
	if s.NativeTerminal {
		if err := tx.Delete(terminalPrompts, s.Id); err != nil {
			return err
		}
	}
	a.terminals.stop(s.GetId())
	a.releaseBridges(s.GetId(), true)
	return nil
}

// wroteIn marks s as one someone wrote in through a client, and says
// whether that changed it: the Node never archives such a session on its
// own. Messages from other sessions come through hand instead.
func wroteIn(s *apppb.Session) bool {
	if s.GetUserSent() {
		return false
	}
	s.UserSent = proto.Bool(true)
	return true
}
