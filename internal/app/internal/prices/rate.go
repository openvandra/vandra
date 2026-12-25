package prices

import "slices"

// Meter names what a rule prices: a kind of token.
type Meter string

const (
	TextIn  Meter = "text_in"
	TextOut Meter = "text_out"
	// CacheRead is prompt read from the cache.
	CacheRead Meter = "cache_read"
	// CacheWrite5m and CacheWrite1h are prompt written to the cache, kept
	// for five minutes and for an hour.
	CacheWrite5m Meter = "cache_write_5m"
	CacheWrite1h Meter = "cache_write_1h"
)

// borrows says which meter's price a meter without one of its own takes:
// the cache is billed as input where its prices are left out.
var borrows = map[Meter]Meter{
	CacheRead:    TextIn,
	CacheWrite5m: TextIn,
	CacheWrite1h: CacheWrite5m,
}

// ContextTokens is the attribute a request's whole prompt is, in tokens,
// for the rules of long prompts.
const ContextTokens = "context_tokens"

// Clause is one condition of a rule: Attr Op Num, as context_tokens > 200000.
type Clause struct {
	Attr string `json:"attr"`
	// Op is ">" or ">=".
	Op  string `json:"op"`
	Num int64  `json:"num"`
}

func (c Clause) holds(attrs map[string]int64) bool {
	v, ok := attrs[c.Attr]
	if !ok {
		return false
	}
	switch c.Op {
	case ">":
		return v > c.Num
	case ">=":
		return v >= c.Num
	}
	return false
}

// Rule is the price of a meter, Per for every PerN units, where all of
// When holds. Per is the provider's own number, as "3" dollars per million
// tokens.
type Rule struct {
	Meter Meter    `json:"meter"`
	When  []Clause `json:"when,omitempty"`
	Per   float64  `json:"per"`
	PerN  int64    `json:"per_n"`
}

// Rate is what a model's tokens cost, in Currency (ISO 4217).
type Rate struct {
	Currency string `json:"currency"`
	Rules    []Rule `json:"rules"`
}

// rule is the rule that prices meter m under attrs: of those whose
// conditions all hold, the one with the most; among as many, the later.
// A meter without one borrows another's.
func (r Rate) rule(m Meter, attrs map[string]int64) (Rule, bool) {
	for {
		best, found := Rule{}, false
		for _, rule := range r.Rules {
			if rule.Meter != m || rule.PerN <= 0 || (found && len(rule.When) < len(best.When)) {
				continue
			}
			holds := true
			for _, c := range rule.When {
				holds = holds && c.holds(attrs)
			}
			if holds {
				best, found = rule, true
			}
		}
		if found {
			return best, true
		}
		next, ok := borrows[m]
		if !ok {
			return Rule{}, false
		}
		m = next
	}
}

// Tokens are what one request used. Input is the prompt read uncached;
// CacheWriteUnstated is written to the cache for a lifetime the record
// does not say.
type Tokens struct {
	Input, CacheRead, CacheWrite, CacheWriteHour, CacheWriteUnstated, Output int64
}

// Prompt is the request's whole prompt.
func (t Tokens) Prompt() int64 {
	return t.Input + t.CacheRead + t.CacheWrite + t.CacheWriteHour + t.CacheWriteUnstated
}

// Cost is what t costs in dollars; false if a token it used has no price,
// or the rate is in another currency.
func (r Rate) Cost(t Tokens) (float64, bool) {
	if r.Currency != "USD" || t.CacheWriteUnstated > 0 {
		return 0, false
	}
	attrs := map[string]int64{ContextTokens: t.Prompt()}
	cost := 0.0
	for _, q := range []struct {
		m Meter
		n int64
	}{{TextIn, t.Input}, {CacheRead, t.CacheRead}, {CacheWrite5m, t.CacheWrite}, {CacheWrite1h, t.CacheWriteHour}, {TextOut, t.Output}} {
		if q.n == 0 {
			continue
		}
		rule, ok := r.rule(q.m, attrs)
		if !ok {
			return 0, false
		}
		cost += float64(q.n) * rule.Per / float64(rule.PerN)
	}
	return cost, true
}

func (r Rate) priceTiers() ([]PriceTier, bool) {
	if r.Currency != "USD" {
		return nil, false
	}
	baseIn, okIn := r.rule(TextIn, map[string]int64{ContextTokens: 0})
	baseOut, okOut := r.rule(TextOut, map[string]int64{ContextTokens: 0})
	if !okIn || !okOut {
		return nil, false
	}
	tiers := []PriceTier{{
		InputUSD:  rulePerMillion(baseIn),
		OutputUSD: rulePerMillion(baseOut),
	}}
	type threshold struct {
		above  int64
		sample int64
	}
	var cuts []threshold
	for _, rule := range r.Rules {
		for _, c := range rule.When {
			if c.Attr != ContextTokens || c.Num <= 0 {
				continue
			}
			sample := c.Num + 1
			if c.Op == ">=" {
				sample = c.Num
			}
			cuts = append(cuts, threshold{above: c.Num, sample: sample})
		}
	}
	slices.SortFunc(cuts, func(a, b threshold) int {
		if a.sample != b.sample {
			if a.sample < b.sample {
				return -1
			}
			return 1
		}
		if a.above < b.above {
			return -1
		}
		if a.above > b.above {
			return 1
		}
		return 0
	})
	cuts = slices.Compact(cuts)
	for _, cut := range cuts {
		attrs := map[string]int64{ContextTokens: cut.sample}
		inRule, okIn := r.rule(TextIn, attrs)
		outRule, okOut := r.rule(TextOut, attrs)
		if !okIn || !okOut {
			continue
		}
		inUSD := rulePerMillion(inRule)
		outUSD := rulePerMillion(outRule)
		prev := tiers[len(tiers)-1]
		if inUSD == prev.InputUSD && outUSD == prev.OutputUSD {
			continue
		}
		tiers = append(tiers, PriceTier{Above: cut.above, InputUSD: inUSD, OutputUSD: outUSD})
	}
	return tiers, true
}

func rulePerMillion(r Rule) float64 {
	if r.PerN == 1_000_000 {
		return r.Per
	}
	return r.Per * 1_000_000 / float64(r.PerN)
}
