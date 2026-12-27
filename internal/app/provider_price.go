package app

import (
	"context"
	"crypto/sha256"
	"maps"
	"slices"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/prices"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// priceBook is how what is used through each provider is priced, by its
// id, as the providers are configured now; and, by the name an agent's
// own configuration gives a provider, the reference it is priced at.
type priceBook struct {
	byID map[string]turnPrice
	// unknown are the providers it is not known how to price.
	unknown map[string]bool
	refs    map[string]turnPrice
	sum     [32]byte
}

// providerPrice is how what is used through p is priced, as it is
// configured now; find finds another provider by id, nil if none. False
// says it is not known how. A bridge's answering agent uses its own
// sign-in, priced as this Node's is, by each model's publisher; or a
// provider of the Network, priced as that provider is, not known while
// this Node does not hold it, as one deleted or not yet synced. An
// Exit's provider, of another Network, its own sign-in included, is
// never seen: what is used through it is priced by publisher as an
// estimate.
func providerPrice(p *apppb.Provider, find func(string) *apppb.Provider) (turnPrice, bool) {
	switch p.GetKind() {
	case apppb.ProviderKind_PROVIDER_KIND_ENDPOINT:
		return endpointPrice(p.GetTarget()), true
	case apppb.ProviderKind_PROVIDER_KIND_AGENT_ACCOUNT:
		return turnPrice{publisher: true}, true
	case apppb.ProviderKind_PROVIDER_KIND_BRIDGE:
		id := p.GetEngineProvider()
		switch {
		case p.GetExitId() != "":
			return turnPrice{publisher: true, estimate: true}, true
		case id == "":
			return turnPrice{publisher: true}, true
		}
		switch e := find(id); e.GetKind() {
		case apppb.ProviderKind_PROVIDER_KIND_ENDPOINT:
			return endpointPrice(e.GetTarget()), true
		case apppb.ProviderKind_PROVIDER_KIND_ACCOUNT:
			return turnPrice{publisher: true}, true
		}
		return turnPrice{}, false
	}
	return turnPrice{}, true
}

// endpointPrice is how what is used through an endpoint at t is priced:
// at its catalog provider's prices, else at its reference's, as an
// estimate, else not at all.
func endpointPrice(t *apppb.ProviderTarget) turnPrice {
	if c := t.GetCatalog().GetProvider(); c != "" {
		return turnPrice{at: c}
	}
	return referencePrice(t.GetManual().GetPriceReference())
}

// priceThrough is how what a turn uses through p is priced; nil is the
// agent's own sign-in.
func priceThrough(tx state.Tx, p *Provider) (turnPrice, error) {
	if p == nil {
		return turnPrice{}, nil
	}
	var failed error
	find := func(id string) *apppb.Provider {
		q, err := loadProvider(tx, id)
		if err != nil {
			if !isNotFound(err) {
				failed = err
			}
			return nil
		}
		return q
	}
	q := find(p.ID)
	if q == nil {
		return turnPrice{}, failed
	}
	tp, known := providerPrice(q, find)
	if known || failed != nil {
		return tp, failed
	}
	kind, err := bridgedKind(tx, q)
	return unseenPrice(kind), err
}

// unseenPrice is how a turn through a bridge is priced whose answering
// provider, of kind as its Node listed it, this Node does not hold: an
// account as this Node's own sign-in is; an endpoint, whose prices are
// not seen, by publisher as an estimate; anything else not at all. It is
// recorded on the turn as it starts, and what a turn recorded stands
// while the provider is not held.
func unseenPrice(kind apppb.ProviderKind) turnPrice {
	switch kind {
	case apppb.ProviderKind_PROVIDER_KIND_ACCOUNT:
		return turnPrice{publisher: true}
	case apppb.ProviderKind_PROVIDER_KIND_ENDPOINT:
		return turnPrice{publisher: true, estimate: true}
	}
	return turnPrice{unpriced: true}
}

// loadPriceBook reads how each provider is priced now.
func (a *App) loadPriceBook(ctx context.Context) (*priceBook, error) {
	// Read prices first in a write transaction so any committing provider or
	// reference change is visible before providers are read.
	var row *apppb.Prices
	if err := a.srv.Update(ctx, func(tx state.Tx) (err error) {
		row, err = pricesRow(tx)
		return err
	}); err != nil {
		return nil, err
	}
	all := map[string]*apppb.Provider{}
	if err := a.eachEntity(ctx, providers, func(b []byte) {
		p := &apppb.Provider{}
		if proto.Unmarshal(b, p) == nil {
			all[p.GetId()] = p
		}
	}); err != nil {
		return nil, err
	}
	return newPriceBook(all, row.GetReferences()), nil
}

// A scan prices every page with the same immutable inputs it fingerprints.
type priceSnapshot struct {
	catalog *prices.Prices
	book    *priceBook
}

func (s priceSnapshot) sum() []byte {
	p, b := s.catalog, s.book
	h := sha256.New()
	h.Write([]byte("v1\x00"))
	if p != nil {
		sum := p.Sum()
		h.Write(sum[:])
	}
	if b != nil {
		h.Write(b.sum[:])
	}
	return h.Sum(nil)
}

func newPriceBook(all map[string]*apppb.Provider, refs map[string]*apppb.PriceReference) *priceBook {
	b := &priceBook{byID: map[string]turnPrice{}, unknown: map[string]bool{}, refs: map[string]turnPrice{}}
	find := func(id string) *apppb.Provider { return all[id] }
	h := sha256.New()
	for _, id := range slices.Sorted(maps.Keys(all)) {
		tp, known := providerPrice(all[id], find)
		if !known {
			b.unknown[id] = true
			h.Write(turnPrice{}.key("u", id))
			continue
		}
		b.byID[id] = tp
		h.Write(tp.key("p", id))
	}
	for _, name := range slices.Sorted(maps.Keys(refs)) {
		tp := referencePrice(refs[name])
		if tp.unpriced {
			continue
		}
		b.refs[name] = tp
		h.Write(tp.key("r", name))
	}
	h.Sum(b.sum[:0])
	return b
}

// key is tp, for whom, as bytes to sum.
func (tp turnPrice) key(kind, whom string) []byte {
	flag := func(v bool) string {
		if v {
			return "1"
		}
		return "0"
	}
	return []byte(kind + "\x00" + whom + "\x00" + tp.at + "\x00" + flag(tp.publisher) + flag(tp.unpriced) + flag(tp.estimate) + "\n")
}

// turn is how what turn r used is priced: as its provider is configured
// now, else as its record says.
func (b *priceBook) turn(r *apppb.Turn) turnPrice {
	return b.through(r.GetProvider(), priceOf(r))
}

// through is how what a turn through provider id, priced as recorded
// when it started, is priced: as the provider is configured now; as
// recorded where it is gone, or it is not known how to price it now,
// and then not at all where nothing was recorded.
func (b *priceBook) through(id string, recorded turnPrice) turnPrice {
	if id == "" || b == nil {
		return recorded
	}
	if tp, ok := b.byID[id]; ok {
		return tp
	}
	if b.unknown[id] && recorded == (turnPrice{}) {
		return turnPrice{unpriced: true}
	}
	return recorded
}

// request is how request u is priced, its turn priced as span says: as
// the span says, where it went through a provider; else as the Vandra
// provider the agent's record names, unpriced if that is gone; else as
// the reference of the provider the agent names, where one is set.
func (b *priceBook) request(span turnPrice, u Usage) turnPrice {
	switch {
	case span != turnPrice{} || b == nil:
		return span
	case u.Through != "":
		if tp, ok := b.byID[u.Through]; ok {
			return tp
		}
		return turnPrice{unpriced: true}
	}
	return b.refs[u.Provider]
}
