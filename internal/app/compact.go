package app

import (
	"strings"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

// isCompact says whether text typed as a message asks for a compaction;
// a command picked from a list comes with a space after it.
func isCompact(text string) bool { return strings.TrimSpace(text) == "/compact" }

func (a *App) compact(tx state.Tx, m *apppb.CompactSession) error {
	return a.compactAs(tx, m, nil, "", "")
}

// compactAs compacts for guest, nil for this Network's own, after what is
// queued; one already last in the queue stands for it. sent is the
// sent_id of the message that asked for it, if one did.
func (a *App) compactAs(tx state.Tx, m *apppb.CompactSession, guest *apppb.Guest, sent, sender string) error {
	s, err := loadSession(tx, m.GetSessionId())
	if err != nil {
		return err
	}
	if _, ok := as[Compactor](a.agent(s.GetAgent())); !ok {
		return &state.Rejection{Code: "unavailable", Message: "agent " + s.GetAgent() + " cannot compact on this Node"}
	}
	if s.GetNative() == "" && s.GetForkFrom() == "" {
		return invalid("nothing to compact")
	}
	wrote := wroteIn(s)
	dirty := s.GetUnlisted() || wrote
	s.Unlisted = false
	if s.GetState() != apppb.SessionState_SESSION_STATE_IDLE {
		q, err := loadQueue(tx, s.GetId())
		if err != nil {
			return err
		}
		if order := q.index.GetOrder(); len(order) > 0 {
			last, err := q.entry(order[len(order)-1])
			if err != nil {
				return err
			}
			if last.GetCommand().GetCompact() != nil {
				if sent != "" {
					return &state.Rejection{Code: "busy", Message: "a compaction is already queued"}
				}
				return saveIf(tx, s, dirty)
			}
		}
	}
	c := &apppb.QueuedCommand{Kind: &apppb.QueuedCommand_Compact{Compact: &apppb.CompactSession{SessionId: s.GetId()}}}
	changed, err := a.submit(tx, s, &apppb.QueuedMessage{Command: c, Guest: guest, SentId: sent, Sender: sender}, false)
	if err != nil {
		return err
	}
	return saveIf(tx, s, dirty || changed)
}
