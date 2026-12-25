package app

import (
	"cmp"

	"github.com/openvandra/vandra/internal/apppb"
)

// turnPrice is at whose prices what a turn used is priced: the zero value
// at the provider the agent says served each request, as on its own
// sign-in; else at the catalog provider of the endpoint it went through,
// at each model's publisher's, or, through one whose prices are not
// known, not at all. estimate marks prices that are not the endpoint's
// own but a reference's.
type turnPrice struct {
	at        string
	publisher bool
	unpriced  bool
	estimate  bool
}

// priceOf is how what turn r used is priced, as its record says.
func priceOf(r *apppb.Turn) turnPrice {
	switch p := r.GetPriced().(type) {
	case *apppb.Turn_PricedAt:
		return turnPrice{at: p.PricedAt}
	case *apppb.Turn_Unpriced:
		return turnPrice{unpriced: p.Unpriced}
	case *apppb.Turn_ByPublisher:
		return turnPrice{publisher: p.ByPublisher}
	case *apppb.Turn_Estimated:
		return referencePrice(p.Estimated)
	}
	return turnPrice{}
}

// record says tp on r.
func (tp turnPrice) record(r *apppb.Turn) {
	switch {
	case tp.unpriced:
		r.Priced = &apppb.Turn_Unpriced{Unpriced: true}
	case tp.estimate:
		r.Priced = &apppb.Turn_Estimated{Estimated: tp.reference()}
	case tp.publisher:
		r.Priced = &apppb.Turn_ByPublisher{ByPublisher: true}
	case tp.at != "":
		r.Priced = &apppb.Turn_PricedAt{PricedAt: tp.at}
	default:
		r.Priced = nil
	}
}

// reference is the reference an estimate is made at.
func (tp turnPrice) reference() *apppb.PriceReference {
	if tp.publisher {
		return &apppb.PriceReference{By: &apppb.PriceReference_Publisher{Publisher: true}}
	}
	return &apppb.PriceReference{By: &apppb.PriceReference_Catalog{Catalog: tp.at}}
}

// referencePrice is how what is used through a provider priced at r is
// priced: unpriced where r names nothing.
func referencePrice(r *apppb.PriceReference) turnPrice {
	switch {
	case r.GetCatalog() != "":
		return turnPrice{at: r.GetCatalog(), estimate: true}
	case r.GetPublisher():
		return turnPrice{publisher: true, estimate: true}
	}
	return turnPrice{unpriced: true}
}

// provider is the catalog provider a request the agent says reported
// served is priced at, "" for its model's publisher; false if it is not
// priced.
func (tp turnPrice) provider(reported string) (string, bool) {
	if tp.publisher {
		return "", !tp.unpriced
	}
	return cmp.Or(tp.at, reported), !tp.unpriced
}
