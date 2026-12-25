package app

import (
	"context"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const sessionCapabilitiesQuery = "session.capabilities"

func capabilitiesFor(id string, agent Agent) *apppb.SessionCapabilities {
	if _, ok := as[ClaudeMemory](agent); id != "claude" || !ok {
		return nil
	}
	return &apppb.SessionCapabilities{ClaudeAutoMemory: true}
}

type sessionCapabilities struct{ a *App }

func (q sessionCapabilities) Query(_ context.Context, _ keywire.Peer, _ []byte) ([]byte, error) {
	return proto.Marshal(&apppb.SessionCapabilities{
		ClaudeAutoMemory: capabilitiesFor("claude", q.a.agent("claude")).GetClaudeAutoMemory(),
		ArchiveCascade:   true,
	})
}

func requireArchiveCascade(ctx context.Context, cl *state.Client) error {
	b, err := cl.Query(ctx, sessionCapabilitiesQuery, nil)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var caps apppb.SessionCapabilities
	if err != nil || proto.Unmarshal(b, &caps) != nil || !caps.GetArchiveCascade() {
		return archiveUpgrade()
	}
	return nil
}

// Older Nodes discard unknown fields in both JSON session actions and
// protobuf token calls. Require a positive answer before sending either.
func requireClaudeMemory(ctx context.Context, cl *state.Client) error {
	b, err := cl.Query(ctx, sessionCapabilitiesQuery, nil)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var caps apppb.SessionCapabilities
	if err != nil || proto.Unmarshal(b, &caps) != nil || !caps.GetClaudeAutoMemory() {
		return &state.Rejection{Code: "unsupported", Message: "the target Node did not confirm support for claude_auto_memory"}
	}
	return nil
}
