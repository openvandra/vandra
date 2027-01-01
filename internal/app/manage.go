package app

import (
	"context"
	"strings"
	"unicode"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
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

func (a *App) chooseClaudeMemory(s *apppb.Session, value *string) error {
	if value == nil {
		return nil
	}
	if !capabilitiesFor(s.GetAgent(), a.agent(s.GetAgent())).GetClaudeAutoMemory() || s.GetNativeTerminal() {
		return invalid("claude_auto_memory is supported only by Claude Code (claude) chat sessions")
	}
	switch *value {
	case "default":
		s.ClaudeAutoMemory = ""
	case "on", "off":
		s.ClaudeAutoMemory = *value
	default:
		return invalid("claude_auto_memory must be default, on or off")
	}
	return nil
}

func (a *App) updateSessionCmd(tx state.Tx, peer keywire.Peer, m *apppb.UpdateSession, reaches func(*apppb.Session) bool) error {
	s, err := loadSession(tx, m.GetSessionId())
	if err != nil {
		return err
	}
	return a.updateSessionCmdWith(tx, peer, s, m, reaches, false)
}

func (a *App) updateSessionCmdWith(tx state.Tx, peer keywire.Peer, s *apppb.Session, m *apppb.UpdateSession, reaches func(*apppb.Session) bool, allowAccountSwitch bool) error {
	if m.ExitPrivacy != nil {
		if !device(peer) {
			return forbidden()
		}
		if s.State == apppb.SessionState_SESSION_STATE_RUNNING {
			return invalid("change Exit privacy between turns")
		}
		if err := chooseExitPrivacy(s, m.ExitPrivacy); err != nil {
			return err
		}
	}
	if m.CompactThreshold != nil {
		if m.GetCompactThreshold() == -1 {
			s.CompactThreshold = nil
		} else {
			if err := validateThreshold(m.GetCompactThreshold()); err != nil {
				return err
			}
			if _, ok := as[IdleCompactor](a.agent(s.GetAgent())); !ok || s.GetNativeTerminal() {
				return invalid("this session does not support idle compaction")
			}
			s.CompactThreshold = m.CompactThreshold
		}
	}
	if m.CompactPriority != nil {
		switch m.GetCompactPriority() {
		case "inherit", "on", "off":
			s.CompactPriority = m.GetCompactPriority()
		default:
			return invalid("compactPriority must be inherit, on or off")
		}
	}
	if err := a.chooseClaudeMemory(s, m.ClaudeAutoMemory); err != nil {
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
		var modelErr error
		if allowAccountSwitch {
			modelErr = a.updateModelAllowAccountSwitch(tx, s, m.Provider, m.Model, m.Effort)
		} else {
			modelErr = a.updateModel(tx, s, m.Provider, m.Model, m.Effort)
		}
		if modelErr != nil {
			return modelErr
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
		if !a.routerKnown(context.Background(), m.GetRouter()) {
			return invalid("router unavailable on this Node")
		}
		s.Router = m.GetRouter()
	}
	if m.Parent != nil {
		if err := a.reparent(tx, s, *m.Parent, reaches); err != nil {
			return err
		}
	}
	if err := saveSession(tx, s); err != nil {
		return err
	}
	if m.CompactThreshold != nil || m.CompactPriority != nil {
		if err := a.touchCompactConfig(tx, s.Id); err != nil {
			return err
		}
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
	if _, terminalOnly := as[TerminalAgent](a.agent(s.GetAgent())); terminalOnly && !s.GetNativeTerminal() {
		return &state.Rejection{Code: "invalid", Message: "legacy terminal sessions are read-only"}
	}
	if err := a.relist(tx, s); err != nil {
		return err
	}
	if err := saveSession(tx, s); err != nil {
		return err
	}
	return syncPastTitle(tx, s)
}

func archiveWork(tx state.Tx, s *apppb.Session) (bool, error) {
	q, err := loadQueue(tx, s.GetId())
	if err != nil {
		return false, err
	}
	return s.GetState() != apppb.SessionState_SESSION_STATE_IDLE || s.GetRetry() != nil || q.starting() != nil ||
		q.index.GetWaitingForSlot() || q.index.GetWaitingForMemory() || len(q.index.GetOrder()) > 0 && !q.index.GetPaused(), nil
}

const (
	codeHasDescendants = "has_descendants"

	// codeNotIdle refuses to archive a session at work; codeArchived refuses to
	// hand an archived session a message, which would take it back to
	// the lists unasked.
	codeNotIdle  = "not_idle"
	codeArchived = "archived"
)

// refuseArchived refuses work handed to s, archived: only the person, on
// a device, takes it back to the lists by writing in it, or unarchives it.
func refuseArchived(s *apppb.Session) error {
	if s.GetUnlisted() {
		return &state.Rejection{Code: codeArchived, Message: "the session is archived; unarchive it first (session_unarchive)"}
	}
	return nil
}

// unlistAll takes s, and started, out of the lists.
func (a *App) unlistAll(tx state.Tx, s *apppb.Session, started []*apppb.Session) error {
	if err := a.unlistOnly(tx, s); err != nil {
		return err
	}
	for _, c := range started {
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
	if err := a.endSessionWatches(tx, s); err != nil {
		return err
	}
	if _, err := a.withdrawPrompts(tx, s, apppb.PromptWithdrawal_PROMPT_WITHDRAWAL_ARCHIVED); err != nil {
		return err
	}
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
	a.plans.archived(s.GetId())
	a.releaseBridges(s.GetId(), true)
	if err := tx.Drop(secretRefs(s.GetId())); err != nil {
		return err
	}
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
