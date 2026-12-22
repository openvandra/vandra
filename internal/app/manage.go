package app

import (
	"context"
	"fmt"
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
		if err := a.updateModel(tx, s, m.Provider, m.Model, m.Effort); err != nil {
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

// Check access before naming descendants. The list and the writes share
// one transaction, including the decision about which sessions are idle.
func (a *App) archiveWithin(tx state.Tx, m *apppb.ArchiveSession, check func(*apppb.Session) error) (*apppb.ArchiveResult, error) {
	s, err := loadSession(tx, m.GetSessionId())
	if err != nil {
		return nil, err
	}
	if err := check(s); err != nil {
		return nil, err
	}
	all, err := a.descendants(tx, s)
	if err != nil {
		return nil, err
	}
	return a.archiveTree(tx, s, all, m.GetCascade(), check)
}

func (a *App) archiveTree(tx state.Tx, s *apppb.Session, all []*apppb.Session, cascade bool, check func(*apppb.Session) error) (*apppb.ArchiveResult, error) {
	var names []string
	var idle []*apppb.Session
	ctx, cancel := context.WithTimeout(context.Background(), processProviderAsk)
	defer cancel()
	out := &apppb.ArchiveResult{Status: "archived"}
	for _, child := range all {
		if child.GetUnlisted() {
			continue
		}
		if cascade {
			busy, err := a.working(ctx, tx, child)
			if err != nil {
				return nil, err
			}
			if busy {
				continue
			}
		}
		if err := check(child); err != nil {
			return nil, err
		}
		if !cascade {
			names = append(names, fmt.Sprintf("%s %q", child.Id, child.Title))
			continue
		}
		idle = append(idle, child)
		out.Cascaded = append(out.Cascaded, &apppb.ArchiveResult_Descendant{Id: child.Id, Title: child.Title})
	}
	if err := a.archivable(ctx, tx, s); err != nil {
		return nil, err
	}
	if len(names) > 0 {
		msg := "review listed descendants before setting cascade=true to archive idle ones: " + strings.Join(names, ", ")
		return &apppb.ArchiveResult{Status: codeHasDescendants, Refusal: &msg}, nil
	}
	return out, a.unlistAll(tx, s, idle)
}

// archivable refuses to archive s while it works or has work about to
// start: a queued message would start a turn after the archive, and the
// archive would not hold. A paused queue waits for the person.
func (a *App) archivable(ctx context.Context, tx state.Tx, s *apppb.Session) error {
	busy, err := a.working(ctx, tx, s)
	if err != nil || !busy {
		return err
	}
	return &state.Rejection{Code: codeNotIdle, Message: "the session has work or may wake independently. Let work settle and stop any resting process before archiving"}
}

// working says whether s runs, its agent included, awake on its own
// before the Node has followed it; or has work the Node would start by
// itself: a resume, a starting entry, one waiting for a slot or memory,
// or a queue not paused.
func (a *App) working(ctx context.Context, tx state.Tx, s *apppb.Session) (bool, error) {
	if a.mayWake(ctx, s) {
		return true, nil
	}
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
