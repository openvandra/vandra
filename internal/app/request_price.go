package app

import (
	"github.com/openvandra/vandra/internal/app/internal/prices"
	"github.com/openvandra/vandra/internal/apppb"
)

// charge is what one request cost, and the model it was priced as, nil
// if the prices know none; why says why it is not priced, unset if it is.
type charge struct {
	model    *prices.Model
	cost     prices.Cost
	why      apppb.UnpricedReason
	estimate bool
}

// priceRequest prices request u at p, as tp says.
func priceRequest(p *prices.Prices, tp turnPrice, u Usage) charge {
	provider, priced := tp.provider(u.Provider)
	m, known := p.Lookup(provider, u.Model)
	c := charge{estimate: tp.estimate}
	if known {
		c.model = m
	}
	switch {
	case !priced:
		c.why = apppb.UnpricedReason_UNPRICED_REASON_ENDPOINT
	case u.Unpriced:
		c.why = apppb.UnpricedReason_UNPRICED_REASON_SPEED
	case !known:
		c.why = apppb.UnpricedReason_UNPRICED_REASON_MODEL
	default:
		var ok bool
		if c.cost, ok = m.Cost(prices.Tokens(u.Tokens), u.At); !ok {
			c.why = apppb.UnpricedReason_UNPRICED_REASON_MODEL
			if u.Tokens.CacheWriteUnstated > 0 {
				c.why = apppb.UnpricedReason_UNPRICED_REASON_CACHE_LIFETIME
			}
		}
	}
	return c
}

// countWhy counts a request not priced for why in w; one of a model the
// prices do not cover counts in none.
func countWhy(w *apppb.UnpricedCounts, why apppb.UnpricedReason) {
	switch why {
	case apppb.UnpricedReason_UNPRICED_REASON_ENDPOINT:
		w.Endpoint++
	case apppb.UnpricedReason_UNPRICED_REASON_CACHE_LIFETIME:
		w.CacheLifetime++
	case apppb.UnpricedReason_UNPRICED_REASON_SPEED:
		w.Speed++
	}
}
