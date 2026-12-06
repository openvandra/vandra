package app

import (
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// bridgeOffers keeps the answering Node's listing fetched when opening a
// bridge. One record per Node replaces its previous listing.
const bridgeOffers = "bridge-engines"

func bridgeOffered(tx state.Tx, p *apppb.Provider) ([]*apppb.Model, bool, error) {
	b, ok, err := tx.Get(bridgeOffers, p.GetNode())
	if err != nil || !ok {
		return nil, false, err
	}
	listing := &apppb.Engines{}
	if err := proto.Unmarshal(b, listing); err != nil {
		return nil, false, err
	}
	list, known := engineOffered(listing, p)
	return list, known, nil
}
