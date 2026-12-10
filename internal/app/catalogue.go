package app

import (
	"context"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/vandra/internal/app/internal/api"
)

const catalogueQuery = "api.catalogue"

// catalogue answers "api.catalogue": the API as far as its caller may use
// it, for a client to be written from.
type catalogue struct{ a *App }

func (q catalogue) Query(_ context.Context, peer keywire.Peer, _ []byte) ([]byte, error) {
	caller, err := q.a.callerKind(peer)
	if err != nil {
		return nil, forbidden()
	}
	return api.Descriptors(caller)
}
