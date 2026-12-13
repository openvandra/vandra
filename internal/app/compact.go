package app

import (
	"context"
	"strings"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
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
	dirty := wroteIn(s) || s.GetUnlisted()
	s.Unlisted = false
	result := &apppb.CompactResult{State: "started"}
	q, err := loadQueue(tx, s.GetId())
	if err != nil {
		return nil, err
	}
	if s.GetState() == apppb.SessionState_SESSION_STATE_IDLE {
		// A typed /compact with its own delivery receipt cannot join
		// another entry: the original sender keeps that entry's receipt.
		if entry.GetSentId() == "" {
			match, err := q.matchingCompaction(m.GetInstructions())
			if err != nil {
				return nil, err
			}
			if match != nil {
				if err := a.mayRun(tx, s, useOf(entry)); err != nil {
					return nil, err
				}
				if err := a.startEntry(q, s, match, apppb.StartReason_START_REASON_IDLE_COMPACT); err != nil {
					return nil, err
				}
				result.Joined = true
				result.ReusedId = proto.Int64(match.GetId())
				return result, saveSession(tx, s)
			}
		}
		// A sole compaction that could not be joined stays queued.
		if len(q.index.Order) == 1 {
			head, err := q.head()
			if err != nil {
				return nil, err
			}
			if head.GetCommand().GetCompact() != nil {
				return nil, &state.Rejection{Code: "busy", Message: "a compaction is already queued"}
			}
		}
		if err := a.advanceQueue(q, s, apppb.StartReason_START_REASON_IDLE_COMPACT); err != nil {
			return nil, err
		}
		dirty = dirty || s.GetState() == apppb.SessionState_SESSION_STATE_RUNNING
	}
	if s.GetState() != apppb.SessionState_SESSION_STATE_IDLE {
		order := q.index.GetOrder()
		canJoin := entry.GetSentId() == ""
		// Selecting the last entry clears the index pause. The selected
		// compaction still owns its snapshot when more messages arrive.
		if s.GetState() == apppb.SessionState_SESSION_STATE_RUNNING {
			current, err := openCompaction(tx, s, q)
			if err != nil {
				return nil, err
			}
			if current != nil && (len(order) == 0 || current.keepQueuePaused) {
				if canJoin && current.instructions == m.GetInstructions() {
					result.Joined = true
					return result, saveIf(tx, s, dirty)
				}
				if len(order) == 0 {
					return nil, &state.Rejection{Code: "busy", Message: "another compaction is running"}
				}
			}
		}
		if canJoin && (q.index.GetPaused() || s.GetState() == apppb.SessionState_SESSION_STATE_CANCELLING) {
			head, err := q.head()
			if err != nil {
				return nil, err
			}
			if c := head.GetCommand().GetCompact(); c != nil && c.GetInstructions() == m.GetInstructions() {
				result.Joined = true
				result.State = "queued"
				result.Position = proto.Uint32(1)
				return result, saveIf(tx, s, dirty)
			}
		}
		result.State = "queued"
		result.Position = proto.Uint32(uint32(len(order) + 1))
		if len(order) > 0 {
			last, err := q.entry(order[len(order)-1])
			if err != nil {
				return nil, err
			}
			if prev := last.GetCommand().GetCompact(); prev != nil {
				if entry.GetSentId() != "" || prev.GetInstructions() != m.GetInstructions() {
					return nil, &state.Rejection{Code: "busy", Message: "a compaction is already queued"}
				}
				result.Position = proto.Uint32(uint32(len(order)))
				result.Joined = true
				return result, saveIf(tx, s, dirty)
			}
		}
	}
	entry.Command = &apppb.QueuedCommand{Kind: &apppb.QueuedCommand_Compact{Compact: m}}
	changed, err := a.submit(tx, s, entry, false)
	if err != nil {
		return nil, err
	}
	return result, saveIf(tx, s, dirty || changed)
}

type activeCompaction struct {
	instructions    string
	keepQueuePaused bool
}

func openCompaction(tx state.Tx, s *apppb.Session, q *sessionQueue) (*activeCompaction, error) {
	if starting := q.starting(); starting != nil {
		cmd := starting.GetCommand().GetCompact()
		if cmd == nil {
			return nil, nil
		}
		return &activeCompaction{instructions: cmd.GetInstructions(), keepQueuePaused: starting.GetKeepQueuePaused()}, nil
	}
	if s.GetTurns() == 0 {
		return nil, nil
	}
	r, ok, err := loadTurn(tx, s.GetId(), turnID(s.GetTurns()))
	if err != nil || !ok || !r.GetCompaction() || r.GetOutcome() != nil {
		return nil, err
	}
	return &activeCompaction{instructions: r.GetCompactInstructions(), keepQueuePaused: r.GetKeepQueuePaused()}, nil
}

// Only an explicit idle compaction can select a match beyond the head.
func (q *sessionQueue) matchingCompaction(instructions string) (*apppb.QueuedMessage, error) {
	for i, id := range q.index.GetOrder() {
		entry, err := q.entry(id)
		if err != nil {
			return nil, err
		}
		if c := entry.GetCommand().GetCompact(); c != nil {
			if c.GetInstructions() == instructions {
				return entry, nil
			}
			if i == 0 {
				// A different head must run before even an exact match.
				break
			}
		}
	}
	return nil, nil
}
