// Package exit answers bridge turns and lists the engines available here.
package exit

import (
	"context"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/vandra/internal/apppb"
	"github.com/Bowl42/vandra/internal/bridge"
)

type Grants interface {
	Peer(keywire.Peer) error
	Open(keywire.Peer, *apppb.EngineOpen) error
	Begin(context.Context, keywire.Peer, *apppb.EngineOpen) (context.Context, func(*apppb.BridgeUsage), error)
	Use(context.Context, string, string) error
	AnswersBridges(context.Context, string) (allowed, own bool)
}
type Engines interface {
	Engine(string) bridge.Engine
	Offered() []Offered
}
type Offered struct {
	ID, Name           string
	GlobalInstructions bool
}
type Providers interface {
	Resolve(context.Context, string, string) (*bridge.Provider, error)
	With(string, *apppb.Provider) (*bridge.Provider, error)
	Stored(context.Context) []*apppb.Provider
}
type Limits interface {
	BridgeLimits(string, *bridge.Provider) func(context.Context, []*apppb.LimitWindow) error
}
type Catalog interface {
	Models(context.Context) map[string][]*apppb.Model
	// ResolveModel names the model agent's listed id stands for, as the agent
	// names it in its requests ("claude-opus-5-5" for "opus"); empty if
	// unknown or the id is already one.
	ResolveModel(agent, id string) string
}
type Server struct {
	Grants    Grants
	Engines   Engines
	Providers Providers
	Limits    Limits
	Catalog   Catalog
}
