package app

import (
	"slices"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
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

// bridgedKind is the kind of p's provider on its answering Node, as that
// Node last listed it; unspecified if it did not.
func bridgedKind(tx state.Tx, p *apppb.Provider) (apppb.ProviderKind, error) {
	b, ok, err := tx.Get(bridgeOffers, p.GetNode())
	if err != nil || !ok {
		return apppb.ProviderKind_PROVIDER_KIND_UNSPECIFIED, err
	}
	listing := &apppb.Engines{}
	if err := proto.Unmarshal(b, listing); err != nil {
		return apppb.ProviderKind_PROVIDER_KIND_UNSPECIFIED, err
	}
	for _, e := range listing.GetEngines() {
		if e.GetAgent() != p.GetEngine() {
			continue
		}
		if i := slices.IndexFunc(e.GetProviders(), func(x *apppb.EngineProvider) bool { return x.GetId() == p.GetEngineProvider() }); i >= 0 {
			return e.GetProviders()[i].GetKind(), nil
		}
	}
	return apppb.ProviderKind_PROVIDER_KIND_UNSPECIFIED, nil
}
