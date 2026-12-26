package app

import (
	"context"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/app/internal/api"
)

const catalogueQuery = "api.catalogue"

// catalogue answers "api.catalogue": the API as far as its caller may use
// it, for a client to be written from.
type catalogue struct{ a *App }

func (q catalogue) Query(ctx context.Context, peer keywire.Peer, _ []byte) ([]byte, error) {
	if t, ok := tokenFrom(ctx, peer); ok {
		return api.TokenDescriptors(t.GetLevel())
	}
	caller, err := q.a.callerKind(ctx, peer)
	if err != nil {
		return nil, forbidden()
	}
	return api.Descriptors(caller)
}
