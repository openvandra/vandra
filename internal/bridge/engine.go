package bridge

import (
	"context"

	"github.com/Bowl42/vandra/internal/apppb"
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
	// Release ends the runs answering session's conversations: all of
	// them where ended, as the session asks no more of them; else, a turn
	// of it having stopped or failed, those answering it or waiting on
	// calls, whose results will not come.
	Release(ctx context.Context, session string, ended bool) error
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
	// Records, if set, keeps the engine's agent's own records of the
	// conversation with the caller, and gives them back.
	Records RecordStore
	// Limits, if set, keeps what the engine saw of its plan's limits
	// while answering.
	Limits func(ctx context.Context, windows []*apppb.LimitWindow) error
}

// Provider is the provider a turn is to use.
type Provider struct {
	// ID is Vandra's, stable while the provider exists.
	ID   string
	Name string
	Kind apppb.ProviderKind
	// Dialect is the one the agent reaches an endpoint through, of those
	// it lists in ProviderDialects.
	Dialect string
	// BaseURL is an endpoint's, for Dialect, as its target resolves.
	BaseURL string
	// CatalogProvider is the model catalog's id of the provider an
	// endpoint's target names; empty for a relay, an account or a bridge.
	CatalogProvider string
	// SecretFile holds the key or token alone, readable only by the user.
	// Agents hand its path on rather than its content where they can.
	SecretFile string
	// Models are the models it offers; none is the agent's own choice.
	Models []string
	// ContextWindow is the window, in tokens, of the model answering,
	// where known, as a bridge's engine tells it: the agent is to compact
	// within it.
	ContextWindow int64
	// Bridged says the endpoint is a bridge, whose requests leave from
	// another Node: the agent is to send nothing else from this one it can
	// keep from sending, such as telemetry.
	Bridged bool
}
