package app

import (
	"context"
	"crypto/sha256"
	"maps"
	"slices"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// priceBook is how what is used through each provider is priced, by its
// id, as the providers are configured now; and, by the name an agent's
// own configuration gives a provider, the reference it is priced at.
type priceBook struct {
	byID map[string]turnPrice
	refs map[string]turnPrice
	sum  [32]byte
}

// providerPrice is how what is used through p is priced, as it is
// configured now; find finds another provider by id, nil if none. A
// bridge's answering agent uses its own sign-in, priced as this Node's
// is, by each model's publisher; or an endpoint of the Network, priced as
// that endpoint is.
func providerPrice(p *apppb.Provider, find func(string) *apppb.Provider) turnPrice {
	switch p.GetKind() {
	case apppb.ProviderKind_PROVIDER_KIND_ENDPOINT:
		return endpointPrice(p.GetTarget())
	case apppb.ProviderKind_PROVIDER_KIND_BRIDGE:
		if id := p.GetEngineProvider(); id != "" && p.GetExitId() == "" {
			if e := find(id); e.GetKind() == apppb.ProviderKind_PROVIDER_KIND_ENDPOINT {
				return endpointPrice(e.GetTarget())
			}
		}
		return turnPrice{publisher: true}
	}
	return turnPrice{}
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
	tp := providerPrice(q, find)
	return tp, failed
}

// loadPriceBook reads how each provider is priced now.
func (a *App) loadPriceBook(ctx context.Context) (*priceBook, error) {
	all := map[string]*apppb.Provider{}
	if err := a.eachEntity(ctx, providers, func(b []byte) {
		p := &apppb.Provider{}
		if proto.Unmarshal(b, p) == nil {
			all[p.GetId()] = p
		}
	}); err != nil {
		return nil, err
	}
	var row *apppb.Prices
	if err := a.srv.Update(ctx, func(tx state.Tx) (err error) {
		row, err = pricesRow(tx)
		return err
	}); err != nil {
		return nil, err
	}
	return newPriceBook(all, row.GetReferences()), nil
}

func newPriceBook(all map[string]*apppb.Provider, refs map[string]*apppb.PriceReference) *priceBook {
	b := &priceBook{byID: map[string]turnPrice{}, refs: map[string]turnPrice{}}
	find := func(id string) *apppb.Provider { return all[id] }
	h := sha256.New()
	for _, id := range slices.Sorted(maps.Keys(all)) {
		tp := providerPrice(all[id], find)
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
// now, else, the provider gone, as its record says.
func (b *priceBook) turn(r *apppb.Turn) turnPrice {
	if id := r.GetProvider(); id != "" && b != nil {
		if tp, ok := b.byID[id]; ok {
			return tp
		}
	}
	return priceOf(r)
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
