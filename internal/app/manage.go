package app

import (
	"strings"
	"unicode"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func (a *App) renameSession(tx state.Tx, sessionID, title string) error {
	if err := validTitle(title); err != nil {
		return err
	}
	s, err := loadSession(tx, sessionID)
	if err != nil {
		return err
	}
	s.Title, s.Named = title, true
	if err := saveSession(tx, s); err != nil {
		return err
	}
	return syncPastTitle(tx, s)
}

func validTitle(title string) error {
	if title == "" || len(title) > maxTitle || strings.TrimSpace(title) != title || strings.ContainsFunc(title, unicode.IsControl) {
		return invalid("a title is 1 to 200 bytes on one line, without spaces at either end")
	}
	return nil
}

func (a *App) updateSessionCmd(tx state.Tx, peer keywire.Peer, m *apppb.UpdateSession) error {
	s, err := loadSession(tx, m.GetSessionId())
	if err != nil {
		return err
	}
	if m.Title != nil {
		if err := validTitle(m.GetTitle()); err != nil {
			return err
		}
		s.Title, s.Named = m.GetTitle(), true
	}
	if m.Provider != nil || m.Model != nil || m.Effort != nil {
		agent := a.agent(s.GetAgent())
		if agent == nil {
			return &state.Rejection{Code: "unavailable", Message: "agent " + s.GetAgent() + " is not available on this Node"}
		}
		if _, terminal := as[TerminalAgent](agent); terminal || s.GetNativeTerminal() {
			return invalid("choose the model in the native terminal")
		}
		provider, model, effort := s.GetProvider(), s.GetModel(), s.GetEffort()
		if m.Provider != nil {
			provider = m.GetProvider()
		}
		if m.Model != nil {
			model = m.GetModel()
		}
		if m.Effort != nil {
			effort = m.GetEffort()
		}
		if err := mayRunOwn(tx, s.GetAgent(), provider); err != nil {
			return err
		}
		if err := a.chooseModel(tx, s, provider, model, effort); err != nil {
			return err
		}
		if s.GetLastTurn().GetCode() == "provider_unavailable" || s.GetLastTurn().GetCode() == "model_unavailable" || s.GetLastTurn().GetCode() == "bridge_unavailable" {
			s.LastTurn = nil
		}
	}
	approveWaiting := false
	if m.Permission != nil {
		agent := a.agent(s.GetAgent())
		if agent == nil {
			return &state.Rejection{Code: "unavailable", Message: "agent " + s.GetAgent() + " is not available on this Node"}
		}
		if m.GetPermissionRevision() != s.GetPermissionRevision() {
			return &state.Rejection{Code: "stale", Message: "the permission changed since"}
		}
		if m.GetPermission() == "" {
			return invalid("level must be set")
		}
		if err := choosePermission(s, agent, m.GetPermission()); err != nil {
			return err
		}
		a.touch(s.GetId())
		approveWaiting = m.GetPermission() == dangerous
	}
	if m.Router != nil {
		if !device(peer) {
			return &state.Rejection{Code: "forbidden", Message: "only Network devices choose routers"}
		}
		if err := cleanRouter(m.GetRouter()); err != nil {
			return err
		}
		if m.GetRouter() != "" && m.GetRouter() != "manual" && a.Routers[m.GetRouter()] == nil {
			return invalid("router unavailable on this Node")
		}
		s.Router = m.GetRouter()
	}
	if err := saveSession(tx, s); err != nil {
		return err
	}
	if m.Title != nil {
		if err := syncPastTitle(tx, s); err != nil {
			return err
		}
	}
	if approveWaiting {
		return a.approveWaiting(tx, s.GetId())
	}
	return nil
}

func (a *App) unarchive(tx state.Tx, m *apppb.UnarchiveSession) error {
	s, err := loadSession(tx, m.GetSessionId())
	if err != nil {
		return err
	}
	if !s.GetUnlisted() {
		return nil
	}
	s.Unlisted = false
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
	a.forgetSecrets(s.GetId())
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
