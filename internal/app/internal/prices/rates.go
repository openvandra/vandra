package prices

import (
	"encoding/json"
	"math/big"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/Bowl42/modelwire/catalog"
	"github.com/Bowl42/modelwire/pricing"
)

// rates remember, for a model whose token prices are linear, what one
// token of each meter costs in each tier a request may fall in: the side
// of each threshold of the prices its prompt and output are on, and the
// span between the dates its prices change. A request whose tier is
// known is priced from them, without assessing it again; one near a date
// the prices change is assessed in full.
type rates struct {
	in, out []float64
	// changes are when the prices change, as written; near are the
	// spans around them, wide enough for any time zone.
	changes []time.Time
	near    [][2]time.Time
	// nonlinear are the meters a rule prices otherwise than per token.
	nonlinear map[string]bool
	mu        sync.Mutex
	tiers     map[tier]map[string]float64
}

type tier struct{ in, out, era int }

// maxTiers bounds the tiers remembered of one model.
const maxTiers = 256

// newRates is nil for a model whose prices depend on more than the
// prompt's and output's sizes and the date, as on the hour of the day.
func newRates(m *catalog.Model) *rates {
	books := slices.Clone(m.Prices)
	if m.Provider != nil {
		books = append(books, m.Provider.Prices...)
	}
	r := &rates{nonlinear: map[string]bool{}, tiers: map[tier]map[string]float64{}}
	conds := func(cs []catalog.Condition) bool {
		for _, c := range cs {
			if !r.condition(c) {
				return false
			}
		}
		return true
	}
	var of [][2]string
	for _, b := range books {
		if len(b.Caps) > 0 || !r.dates(b.EffectiveFrom, b.EffectiveUntil) {
			return nil
		}
		rules, err := b.Expanded()
		if err != nil {
			return nil
		}
		for _, x := range rules {
			if !conds(x.When) || !r.dates(x.EffectiveFrom, x.EffectiveUntil) {
				return nil
			}
			if x.Above != "" || x.Minimum != "" || x.MinimumUnknown || x.Increment != "" || x.MaxBillable != "" ||
				x.Precision != "" || x.OfUnits != "" || x.AppliesPer != 0 || x.MaxBillablePer != 0 || len(x.BilledWith) > 0 {
				for _, meter := range x.Meter {
					r.nonlinear[meter] = true
				}
			}
			for _, meter := range x.Meter {
				if x.Of != "" {
					of = append(of, [2]string{meter, x.Of})
				}
			}
		}
		for _, a := range b.Adjustments {
			if !conds(a.When) {
				return nil
			}
		}
		for _, a := range b.Allowances {
			if !conds(a.When) {
				return nil
			}
			r.nonlinear[a.Meter] = true
			for _, meter := range a.Meters {
				r.nonlinear[meter] = true
			}
		}
		for _, u := range b.Unbilled {
			if !conds(u.When) {
				return nil
			}
		}
	}
	// A factor of a meter priced otherwise is too.
	for range of {
		for _, x := range of {
			if r.nonlinear[x[1]] {
				r.nonlinear[x[0]] = true
			}
		}
	}
	slices.Sort(r.in)
	slices.Sort(r.out)
	r.in, r.out = slices.Compact(r.in), slices.Compact(r.out)
	slices.SortFunc(r.changes, func(a, b time.Time) int { return a.Compare(b) })
	return r
}

// condition takes the thresholds of c; false if it tests what a tier
// does not hold.
func (r *rates) condition(c catalog.Condition) bool {
	if c.Attr == "time" || c.Op == "within" || c.Time != nil || c.Window != "" ||
		c.AttrValue == "input_tokens" || c.AttrValue == "output_tokens" {
		return false
	}
	var to *[]float64
	switch c.Attr {
	case "input_tokens":
		to = &r.in
	case "output_tokens":
		to = &r.out
	default:
		return true
	}
	if c.AttrValue != "" {
		return false
	}
	for _, n := range []*json.Number{c.Number, c.NumberMax} {
		if n == nil {
			continue
		}
		f, err := strconv.ParseFloat(string(*n), 64)
		if err != nil {
			return false
		}
		*to = append(*to, f)
	}
	return true
}

// dates takes the dates prices change at; false for one not understood.
func (r *rates) dates(ds ...string) bool {
	for _, d := range ds {
		if d == "" {
			continue
		}
		t, err := time.Parse(time.RFC3339, d)
		if err != nil {
			if t, err = time.Parse(time.DateOnly, d); err != nil {
				return false
			}
		}
		r.changes = append(r.changes, t)
		r.near = append(r.near, [2]time.Time{t.Add(-48 * time.Hour), t.Add(48 * time.Hour)})
	}
	return true
}

// tierOf is the tier of a request; false near a change of prices.
func (r *rates) tierOf(t Tokens, at time.Time) (tier, bool) {
	for _, n := range r.near {
		if !at.Before(n[0]) && at.Before(n[1]) {
			return tier{}, false
		}
	}
	era := 0
	for era < len(r.changes) && !at.Before(r.changes[era]) {
		era++
	}
	return tier{side(r.in, t.Prompt()), side(r.out, t.Output), era}, true
}

// side is where n is among thresholds: 0 for none, as a request without
// the count; then, past each, two steps: at it, and beyond it.
func side(thresholds []float64, n int64) int {
	if n == 0 {
		return 0
	}
	s := 1
	for _, x := range thresholds {
		switch f := float64(n); {
		case f > x:
			s += 2
		case f == x:
			return s + 1
		}
	}
	return s
}

// token meters are those of the counts Tokens hold, as the catalog names
// them.
func meters(t Tokens) [5]struct {
	meter string
	n     int64
} {
	return [5]struct {
		meter string
		n     int64
	}{{"text_in", t.Input}, {"cache_read", t.CacheRead}, {"cache_write_" + minutes, t.CacheWrite}, {"cache_write_" + hour, t.CacheWriteHour}, {"text_out", t.Output}}
}

// cost prices t from the rates of its tier; false if they are not known.
func (r *rates) cost(t Tokens, at time.Time) (Cost, bool) {
	k, ok := r.tierOf(t, at)
	if !ok {
		return Cost{}, false
	}
	r.mu.Lock()
	units := r.tiers[k]
	r.mu.Unlock()
	if units == nil {
		return Cost{}, false
	}
	var c Cost
	for _, q := range meters(t) {
		if q.n == 0 {
			continue
		}
		u, ok := units[q.meter]
		if !ok {
			return Cost{}, false
		}
		c.USD += float64(q.n) * u
	}
	if t.CacheRead > 0 {
		in, ok := units["text_in"]
		if !ok {
			return Cost{}, false
		}
		c.Saved = max(0, float64(t.CacheRead)*(in-units["cache_read"]))
	}
	return c, true
}

// learn keeps the rates of the meters assessments of t, all priced in
// dollars, priced per token.
func (r *rates) learn(t Tokens, at time.Time, as ...*pricing.Assessment) {
	k, ok := r.tierOf(t, at)
	if !ok {
		return
	}
	learnt := map[string]float64{}
	for _, a := range as {
		for _, it := range a.Items {
			unit, ok := r.unit(it)
			if !ok {
				return
			}
			for _, p := range it.Parts {
				if r.nonlinear[p.Meter] {
					return
				}
				learnt[p.Meter] = unit
			}
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.tiers) >= maxTiers {
		clear(r.tiers)
	}
	// Those taken up already are shared: they are replaced, not changed.
	units := make(map[string]float64, len(r.tiers[k])+len(learnt))
	for m, u := range r.tiers[k] {
		units[m] = u
	}
	for m, u := range learnt {
		units[m] = u
	}
	r.tiers[k] = units
}

// unit is what one token of item it costs; false where its price is not
// per token alone.
func (r *rates) unit(it pricing.Item) (float64, bool) {
	if r.nonlinear[it.Meter] || len(it.Tiers) != 1 || it.Allowance != nil || it.Billed.Cmp(it.Quantity) != 0 || len(it.Assumes) > 0 {
		return 0, false
	}
	l := it.Tiers[0]
	if l.Above != nil && l.Above.Sign() != 0 || l.Per == nil || l.Per.Sign() == 0 {
		return 0, false
	}
	u, _ := new(big.Rat).Quo(l.Price, l.Per).Float64()
	return u, true
}
