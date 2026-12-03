package app

import (
	"context"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

// Engine is an Agent that can answer other agents' model requests through
// its own sign-in or a provider, with its own tools off: the requester's
// tools are called by the requester, the engine waiting for their results.
type Engine interface {
	// Serve answers turn for caller with p, nil for the agent's own
	// sign-in, sending its events to send until one stops or fails it. A
	// turn whose answer stopped for tool calls is continued by the next
	// turn of the same conversation carrying their results. Cancelling ctx
	// abandons the answer.
	Serve(ctx context.Context, caller BridgeCaller, p *Provider, turn *apppb.BridgeTurn, send func(*apppb.BridgeEvent) error) error
	// Release ends the runs answering session's conversations: the
	// session asks no more of them.
	Release(ctx context.Context, session string) error
}

// BridgeCaller is who a bridged turn comes from.
type BridgeCaller struct {
	// Node is the id of the Node the turn comes from.
	Node string
	// Session is the uri of that Node's session asking; empty for a caller
	// outside a session, told apart by what it asks.
	Session string
	// Seed, if set, gives that session's agent's own record of the
	// conversation, for an engine of the same agent to go on from.
	Seed func(ctx context.Context) (*apppb.BridgeSeed, error)
	// Limits, if set, keeps what the engine saw of its plan's limits
	// while answering.
	Limits func(ctx context.Context, windows []*apppb.LimitWindow) error
}
