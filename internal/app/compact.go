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

func compactCapability(agent Agent, instructions string) error {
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
	if err := compactCapability(a.agent(s.GetAgent()), m.GetInstructions()); err != nil {
		return nil, err
	}
	if s.GetNative() == "" && s.GetForkFrom() == "" {
		return nil, invalid("nothing to compact")
	}
	dirty := wroteIn(s) || s.GetUnlisted()
	s.Unlisted = false
	result := &apppb.CompactResult{State: "started"}
	if s.GetState() != apppb.SessionState_SESSION_STATE_IDLE {
		q, err := loadQueue(tx, s.GetId())
		if err != nil {
			return nil, err
		}
		order := q.index.GetOrder()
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
