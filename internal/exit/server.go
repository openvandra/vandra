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
	// Plans are the kept plan windows of the rows named, those it has.
	Plans(context.Context, []string) []*apppb.ProviderLimits
}
type Catalog interface {
	Models(context.Context) map[string][]*apppb.Model
}
type Server struct {
	Grants    Grants
	Engines   Engines
	Providers Providers
	Limits    Limits
	Catalog   Catalog
	// Windows, when set, keeps the windows its engines report.
	Windows *Windows
	// Answers keeps the answers given, as a requester's link drops; when
	// nil, each turn's is kept only while it runs.
	Answers *Answers
	// Database, when set, records bridge metadata without content.
	Database *Database
	// HideEngineErrors, when set and true, tells borrowers a failure only
	// in the Exit's own words; otherwise they see the engine's.
	HideEngineErrors func() bool
}

func (h Server) hides() bool { return h.HideEngineErrors != nil && h.HideEngineErrors() }
