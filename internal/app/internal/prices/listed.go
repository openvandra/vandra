package prices

import (
	"log/slog"
	"math/big"
	"slices"
	"sync"
	"time"

	"github.com/Bowl42/modelwire/catalog"
	"github.com/Bowl42/modelwire/catalog/embedded"
	"github.com/Bowl42/modelwire/neutral"
	"github.com/Bowl42/modelwire/pricing"
)

// listed is a model the catalog prices, as the provider that serves it
// does, its prices prepared once.
type listed struct {
	model  *catalog.Model
	src    pricing.Source
	rates  *rates
	window int64
	family string
}

// loaded is the catalog, loaded when first needed; nil if it would not
// load, which prices nothing.
var loaded = sync.OnceValue(func() *catalog.Catalog {
	c, err := embedded.Catalog()
	if err != nil {
		slog.Error("prices: the catalog built in does not load", "err", err)
		return nil
	}
	return c
})

// listings are the models looked up, by provider and name, nil for none:
// preparing a model's prices takes far longer than pricing a request.
var listings = struct {
	sync.Mutex
	m map[named]*listed
}{m: map[named]*listed{}}

// findListed finds the model name names under provider, as an offer of
// the provider's or as a model it publishes; nil if the catalog has it
// without prices or not at all.
func findListed(provider, name string) *listed {
	key := named{provider, name}
	listings.Lock()
	l, ok := listings.m[key]
	listings.Unlock()
	if ok {
		return l
	}
	if m := listedModel(provider, name); m != nil {
		l = &listed{model: m, src: pricing.Prepare(m), rates: newRates(m), family: m.Family}
		if m.Text != nil && m.Text.ContextWindow != nil {
			l.window = int64(*m.Text.ContextWindow)
		}
	}
	listings.Lock()
	if len(listings.m) >= maxFound {
		clear(listings.m)
	}
	listings.m[key] = l
	listings.Unlock()
	return l
}

func listedModel(provider, name string) *catalog.Model {
	c := loaded()
	if c == nil {
		return nil
	}
	if p, ok := c.Provider(provider); ok {
		if o, ok := p.Offer(name); ok {
			if m, err := o.Model(); err == nil && hasPrices(m) {
				return m
			}
		}
	}
	m, ok := c.Model(name)
	if !ok {
		m, _, ok = c.Legacy(name)
	}
	if !ok || m.Publisher == nil || m.Publisher.Key != provider || !hasPrices(m) {
		return nil
	}
	return m
}

func hasPrices(m *catalog.Model) bool {
	return len(m.Prices) > 0 || m.Provider != nil && len(m.Provider.Prices) > 0
}

// listedFamily is the family of the model name names in the catalog.
func listedFamily(name string) string {
	c := loaded()
	if c == nil {
		return ""
	}
	m, ok := c.Model(name)
	if !ok {
		m, _, ok = c.Legacy(name)
	}
	if !ok {
		return ""
	}
	return m.Family
}

// listedPublisher is the key of the publisher of the model name names in
// the catalog; "" if it has none.
func listedPublisher(name string) string {
	c := loaded()
	if c == nil {
		return ""
	}
	m, ok := c.Model(name)
	if !ok {
		m, _, ok = c.Legacy(name)
	}
	if !ok || m.Publisher == nil {
		return ""
	}
	return m.Publisher.Key
}

// publishers are the keys of the catalog's models' publishers, sorted.
var publishers = sync.OnceValue(func() []string {
	c := loaded()
	if c == nil {
		return nil
	}
	var out []string
	for _, m := range c.Models() {
		if m.Publisher != nil && !slices.Contains(out, m.Publisher.Key) {
			out = append(out, m.Publisher.Key)
		}
	}
	slices.Sort(out)
	return out
})

// listedCount is how many models the catalog prices.
var listedCount = sync.OnceValue(func() int {
	c := loaded()
	if c == nil {
		return 0
	}
	n := 0
	for _, m := range c.Models() {
		if hasPrices(m) {
			n++
		}
	}
	return n
})

// lifetimes are the catalog's names of the cache lifetimes Tokens count.
const (
	minutes = "5m"
	hour    = "1h"
)

func (l *listed) cost(t Tokens, at time.Time) (Cost, bool) {
	if l.rates != nil && t.CacheWriteUnstated == 0 {
		if c, ok := l.rates.cost(t, at); ok {
			return c, true
		}
	}
	u := neutral.Usage{
		InputTokens:     int(t.Prompt()),
		CacheReadTokens: int(t.CacheRead),
		OutputTokens:    int(t.Output),
		Reported:        neutral.UsageInputTokens | neutral.UsageCacheReadTokens | neutral.UsageOutputTokens,
	}
	if t.CacheWrite > 0 || t.CacheWriteHour > 0 || t.CacheWriteUnstated > 0 {
		u.CacheWriteTokens = make(map[string]int, 3)
		for k, n := range map[string]int64{minutes: t.CacheWrite, hour: t.CacheWriteHour, "": t.CacheWriteUnstated} {
			if n > 0 {
				u.CacheWriteTokens[k] = int(n)
			}
		}
	}
	qs, err := pricing.Quantities(u, l.model)
	if err != nil {
		return Cost{}, false
	}
	attrs := pricing.UsageAttrs(u, catalog.Attrs{Time: at})
	a, err := pricing.Assess(l.src, qs, attrs, inDollars)
	if !dollars(a, err) {
		return Cost{}, false
	}
	usd, _ := a.Total.Float64()
	c := Cost{USD: usd}
	learnt := []*pricing.Assessment{a}
	if t.CacheRead > 0 {
		// What the prompt read from the cache would have cost read
		// uncached: the same prompt, so at the same tier.
		full, err := pricing.Assess(l.src, []pricing.Quantity{{Meter: "text_in", Quantity: big.NewRat(t.CacheRead, 1), From: pricing.FromReport}}, attrs, inDollars)
		if dollars(full, err) {
			saved := new(big.Rat).Set(full.Total)
			for _, it := range a.Items {
				if it.Meter == "cache_read" {
					saved.Sub(saved, it.Amount)
				}
			}
			c.Saved, _ = saved.Float64()
			c.Saved = max(0, c.Saved)
			learnt = append(learnt, full)
		}
	}
	if l.rates != nil && t.CacheWriteUnstated == 0 {
		l.rates.learn(t, at, learnt...)
	}
	return c, true
}

// inDollars picks the dollar book of a provider quoting several currencies.
var inDollars = pricing.WithCurrency("USD")

// priceTiers derives per-million-token input and output USD prices from the
// same prompt-size tier: the base tier and each higher context-token tier.
func (l *listed) priceTiers(at time.Time) ([]PriceTier, bool) {
	inUSD, outUSD, ok := l.unitPricesAt(1, at)
	if !ok {
		return nil, false
	}
	tiers := []PriceTier{{InputUSD: inUSD, OutputUSD: outUSD}}
	if l.rates == nil {
		return tiers, true
	}
	for _, th := range l.rates.in {
		above := int64(th)
		if above <= 0 {
			continue
		}
		inTier, outTier, ok := l.unitPricesAt(above+1, at)
		if !ok {
			continue
		}
		prev := tiers[len(tiers)-1]
		if inTier == prev.InputUSD && outTier == prev.OutputUSD {
			continue
		}
		tiers = append(tiers, PriceTier{Above: above, InputUSD: inTier, OutputUSD: outTier})
	}
	return tiers, true
}

func (l *listed) unitPricesAt(prompt int64, at time.Time) (inUSD, outUSD float64, ok bool) {
	u := neutral.Usage{
		InputTokens:  int(prompt),
		OutputTokens: 1,
		Reported:     neutral.UsageInputTokens | neutral.UsageOutputTokens,
	}
	qs, err := pricing.Quantities(u, l.model)
	if err != nil {
		return 0, 0, false
	}
	attrs := pricing.UsageAttrs(u, catalog.Attrs{Time: at})
	a, err := pricing.Assess(l.src, qs, attrs, inDollars)
	if !dollars(a, err) {
		return 0, 0, false
	}
	var gotIn, gotOut bool
	million := big.NewRat(1_000_000, 1)
	for _, it := range a.Items {
		rate, rok := itemPerMillion(it, million)
		if !rok {
			return 0, 0, false
		}
		switch it.Meter {
		case "text_in":
			inUSD, gotIn = rate, true
		case "text_out":
			outUSD, gotOut = rate, true
		}
	}
	if !gotIn || !gotOut {
		return 0, 0, false
	}
	return inUSD, outUSD, true
}

func itemPerMillion(it pricing.Item, million *big.Rat) (float64, bool) {
	if len(it.Tiers) > 0 {
		last := it.Tiers[len(it.Tiers)-1]
		if last.Price != nil && last.Per != nil && last.Per.Sign() != 0 {
			perM := new(big.Rat).Quo(last.Price, last.Per)
			perM.Mul(perM, million)
			v, _ := perM.Float64()
			return v, true
		}
	}
	if it.Amount == nil || it.Quantity == nil || it.Quantity.Sign() == 0 {
		return 0, false
	}
	perM := new(big.Rat).Quo(it.Amount, it.Quantity)
	perM.Mul(perM, million)
	v, _ := perM.Float64()
	return v, true
}

// dollars says a is all priced, in US dollars.
func dollars(a *pricing.Assessment, err error) bool {
	return err == nil && a.AllPriced() && (len(a.Items) == 0 || a.Currency == "USD")
}

// DeepSeekFlashModels lists the IDs an endpoint may offer for Flash.
func DeepSeekFlashModels() []string {
	return []string{"deepseek-flash", "deepseek-v4-flash"}
}

// DeepSeekFlashWindow looks up Flash under its publisher even when the
// agent names a custom endpoint as the provider.
func DeepSeekFlashWindow(name string) int64 {
	if slices.Contains(DeepSeekFlashModels(), name) {
		if m, ok := Embedded.Lookup("deepseek", name); ok {
			return m.Window
		}
	}
	return 0
}
