package app

import (
	"context"
	"slices"
	"strings"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// isCompact says whether text typed as a message asks for a compaction;
// a command picked from a list comes with a space after it.
func isCompact(text string) bool { return strings.TrimSpace(text) == "/compact" }

func (a *App) compactCmd(ctx context.Context, c state.Call) error {
	var m apppb.CompactSession
	if proto.Unmarshal(c.Payload, &m) != nil {
		return invalid("malformed payload")
	}
	return a.compactCall(c, &m, &apppb.QueuedMessage{ViaToken: viaToken(ctx, c.Peer)})
}

func (a *App) compactCall(c state.Call, m *apppb.CompactSession, entry *apppb.QueuedMessage) error {
	result, err := a.compactAs(c.Tx, m, entry)
	if err != nil {
		return err
	}
	b, err := proto.Marshal(result)
	if err != nil {
		return err
	}
	return setCallResult(c, b)
}

func compactCapability(s *apppb.Session, agent Agent, instructions string) error {
	if s.GetElsewhere() != nil {
		return &state.Rejection{Code: "elsewhere", Message: "the session runs outside this Node; take it over first"}
	}
	if agent == nil {
		return &state.Rejection{Code: "unavailable", Message: "agent is unavailable on this Node"}
	}
	if _, ok := as[Compactor](agent); !ok {
		return &state.Rejection{Code: "unsupported", Message: "this agent cannot compact its context"}
	}
	if instructions != "" {
		if _, ok := as[InstructedCompactor](agent); !ok {
			return &state.Rejection{Code: "unsupported", Message: "this agent does not support custom compaction instructions. Retry without instructions."}
		}
	}
	return nil
}

func (a *App) compactAs(tx state.Tx, m *apppb.CompactSession, entry *apppb.QueuedMessage) (*apppb.CompactResult, error) {
	s, err := loadSession(tx, m.GetSessionId())
	if err != nil {
		return nil, err
	}
	if a.isSwitching(s.GetId()) {
		return nil, &state.Rejection{Code: "busy", Message: "session is switching accounts; retry in a moment"}
	}
	if entry.Guest != nil || entry.ViaToken != nil {
		if err := refuseArchived(s); err != nil {
			return nil, err
		}
	}
	if len(m.GetInstructions()) > maxPrompt {
		return nil, invalid("instructions must be at most 65536 bytes")
	}
	m.Instructions = strings.TrimSpace(m.GetInstructions())
	if err := compactCapability(s, a.agent(s.GetAgent()), m.GetInstructions()); err != nil {
		return nil, err
	}
	if s.GetNative() == "" && s.GetForkFrom() == "" {
		return nil, invalid("nothing to compact")
	}
	if s.GetProvider() != "" && a.providerSigningIn(s.GetProvider()) {
		return nil, &state.Rejection{Code: "busy", Message: "account is signing in; retry after sign-in finishes"}
	}
	dirty := wroteIn(s) || s.GetUnlisted()
	if err := a.writeIn(tx, s, entry.Guest == nil && entry.ViaToken == nil); err != nil {
		return nil, err
	}
	if m.Priority == "" {
		m.Priority = "normal"
	}
	if m.Priority != "normal" && m.Priority != "urgent" {
		return nil, invalid("priority must be normal or urgent")
	}
	if m.Priority == "urgent" && entry.Guest != nil {
		return nil, forbidden()
	}
	if err := a.mayRun(tx, s, useOf(entry)); err != nil {
		return nil, err
	}
	entry.Priority = m.Priority
	entry.TriggerSource = apppb.TriggerSource_TRIGGER_SOURCE_USER
	if entry.ViaToken != nil {
		entry.TriggerSource = apppb.TriggerSource_TRIGGER_SOURCE_TOKEN
	}
	entry.Command = &apppb.QueuedCommand{Kind: &apppb.QueuedCommand_Compact{Compact: m}}
	q, err := loadQueue(tx, s.Id)
	if err != nil {
		return nil, err
	}
	result := &apppb.CompactResult{State: "started"}
	if s.State == apppb.SessionState_SESSION_STATE_RUNNING && entry.SentId == "" {
		active, err := openCompaction(tx, s, q)
		if err != nil {
			return nil, err
		}
		if active != nil && !active.hasReceipt && (active.automatic || active.priority == m.Priority) && active.instructions == m.Instructions {
			same := len(q.index.Order) == 0
			if !same && m.Priority == "urgent" {
				enabled, err := promotion(tx, s)
				if err != nil {
					return nil, err
				}
				same = enabled || active.keepQueuePaused
			}
			if same {
				result.Joined = true
				return result, saveIf(tx, s, dirty)
			}
		}
	}
	match, err := q.matchingCompaction(entry)
	if err != nil {
		return nil, err
	}
	if match != nil {
		result.Joined = true
		entry = match
		if s.State == apppb.SessionState_SESSION_STATE_IDLE {
			if err := a.advanceQueue(q, s, apppb.StartReason_START_REASON_IDLE_COMPACT); err != nil {
				return nil, err
			}
			dirty = dirty || q.starting() != nil
		}
	} else {
		changed, err := a.submit(tx, s, entry, false)
		if err != nil {
			return nil, err
		}
		dirty = dirty || changed
		q, err = loadQueue(tx, s.Id)
		if err != nil {
			return nil, err
		}
	}
	if i := slices.Index(q.index.Order, entry.Id); i >= 0 {
		result.State = "queued"
		result.Position = proto.Uint32(uint32(i + 1))
	} else if result.Joined {
		result.ReusedId = proto.Int64(entry.Id)
	}
	return result, saveIf(tx, s, dirty)
}

func (q *sessionQueue) matchingCompaction(entry *apppb.QueuedMessage) (*apppb.QueuedMessage, error) {
	if entry.SentId != "" {
		return nil, nil
	}
	for i, id := range q.index.Order {
		if entry.Priority == "normal" && i != len(q.index.Order)-1 {
			continue
		}
		m, err := q.entry(id)
		if err != nil {
			return nil, err
		}
		if c := m.GetCommand().GetCompact(); c != nil && m.SentId == "" && priorityOf(m) == entry.Priority && c.Instructions == entry.Command.GetCompact().Instructions {
			return m, nil
		}
	}
	return nil, nil
}

type activeCompaction struct {
	automatic       bool
	hasReceipt      bool
	priority        string
	instructions    string
	keepQueuePaused bool
}

func openCompaction(tx state.Tx, s *apppb.Session, q *sessionQueue) (*activeCompaction, error) {
	if starting := q.starting(); starting != nil {
		cmd := starting.GetCommand().GetCompact()
		if cmd == nil {
			return nil, nil
		}
		return &activeCompaction{automatic: starting.TriggerSource == apppb.TriggerSource_TRIGGER_SOURCE_NODE_THRESHOLD, priority: priorityOf(starting), hasReceipt: starting.SentId != "", instructions: cmd.GetInstructions(), keepQueuePaused: starting.GetKeepQueuePaused()}, nil
	}
	if s.GetTurns() == 0 {
		return nil, nil
	}
	r, ok, err := loadTurn(tx, s.GetId(), turnID(s.GetTurns()))
	if err != nil || !ok || !r.GetCompaction() || r.GetOutcome() != nil {
		return nil, err
	}
	priority := r.Priority
	if priority == "" {
		priority = "normal"
	}
	return &activeCompaction{automatic: r.TriggerSource == apppb.TriggerSource_TRIGGER_SOURCE_NODE_THRESHOLD, priority: priority, hasReceipt: r.SentId != "", instructions: r.GetCompactInstructions(), keepQueuePaused: r.GetKeepQueuePaused()}, nil
}
