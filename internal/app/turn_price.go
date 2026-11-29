package app

import (
	"cmp"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

// turnPrice is at whose prices what a turn used is priced: the zero value
// at the provider the agent says served each request, as on its own
// sign-in; else at the catalog provider of the endpoint it went through,
// or, through one whose prices are not known, not at all.
type turnPrice struct {
	at       string
	unpriced bool
}

// priceThrough is how what a turn uses through p is priced; nil is the
// agent's own sign-in.
func priceThrough(p *Provider) turnPrice {
	switch {
	case p == nil || p.Kind != apppb.ProviderKind_PROVIDER_KIND_ENDPOINT:
		return turnPrice{}
	case p.CatalogProvider == "":
		return turnPrice{unpriced: true}
	}
	return turnPrice{at: p.CatalogProvider}
}

// priceOf is how what turn r used is priced, as its record says.
func priceOf(r *apppb.Turn) turnPrice {
	return turnPrice{at: r.GetPricedAt(), unpriced: r.GetUnpriced()}
}

// record says tp on r.
func (tp turnPrice) record(r *apppb.Turn) {
	switch {
	case tp.unpriced:
		r.Priced = &apppb.Turn_Unpriced{Unpriced: true}
	case tp.at != "":
		r.Priced = &apppb.Turn_PricedAt{PricedAt: tp.at}
	default:
		r.Priced = nil
	}
}

// provider is the catalog provider a request the agent says reported
// served is priced at; false if it is not priced.
func (tp turnPrice) provider(reported string) (string, bool) {
	return cmp.Or(tp.at, reported), !tp.unpriced
}
