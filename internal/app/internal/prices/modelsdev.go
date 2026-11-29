package prices

import (
	"cmp"
	"encoding/json"
	"errors"
	"slices"
)

// modelsDevRates are dollars per million tokens.
type modelsDevRates struct {
	Input      *float64 `json:"input"`
	Output     *float64 `json:"output"`
	CacheRead  *float64 `json:"cache_read"`
	CacheWrite *float64 `json:"cache_write"`
	Tier       *struct {
		Type string `json:"type"`
		Size int64  `json:"size"`
	} `json:"tier"`
}

type modelsDevModel struct {
	Family string `json:"family"`
	Cost   *struct {
		modelsDevRates
		Tiers    []modelsDevRates `json:"tiers"`
		Over200k *modelsDevRates  `json:"context_over_200k"`
	} `json:"cost"`
	Limit struct {
		Context int64 `json:"context"`
	} `json:"limit"`
}

// FromModelsDev reads models.dev's api.json: per provider, its models'
// costs. Where both are given, its tiers win over its context_over_200k,
// which may name the wrong size. Anthropic bills writing to the cache for
// an hour at twice the input price, which models.dev leaves out.
func FromModelsDev(raw []byte) (Catalog, error) {
	var all map[string]struct {
		Models map[string]modelsDevModel `json:"models"`
	}
	if err := json.Unmarshal(raw, &all); err != nil {
		return nil, err
	}
	c := Catalog{}
	for p, models := range all {
		for name, m := range models.Models {
			if m.Cost == nil || m.Cost.Input == nil || m.Cost.Output == nil {
				continue
			}
			hour := p == "anthropic"
			rules := modelsDevRules(m.Cost.modelsDevRates, hour)
			if len(m.Cost.Tiers) > 0 {
				// Smaller sizes first: of the tiers a prompt is past, the
				// largest applies.
				tiers := slices.Clone(m.Cost.Tiers)
				slices.SortFunc(tiers, func(a, b modelsDevRates) int { return cmp.Compare(size(a), size(b)) })
				for _, t := range tiers {
					if t.Tier != nil && t.Tier.Type == "context" {
						rules = append(rules, modelsDevRules(t, hour, over(t.Tier.Size))...)
					}
				}
			} else if o := m.Cost.Over200k; o != nil {
				rules = append(rules, modelsDevRules(*o, hour, over(200_000))...)
			}
			c.put(p, name, Model{rate: &Rate{Currency: "USD", Rules: rules}, Window: m.Limit.Context, Family: m.Family})
		}
	}
	if len(c) == 0 {
		return nil, errors.New("prices: models.dev priced no model")
	}
	return c, nil
}

func modelsDevRules(r modelsDevRates, hour bool, when ...Clause) []Rule {
	var rules []Rule
	add := func(m Meter, per *float64) {
		if per != nil {
			rules = append(rules, perM(m, *per, when...))
		}
	}
	add(TextIn, r.Input)
	add(TextOut, r.Output)
	add(CacheRead, r.CacheRead)
	add(CacheWrite5m, r.CacheWrite)
	if hour && r.Input != nil {
		rules = append(rules, perM(CacheWrite1h, 2**r.Input, when...))
	}
	return rules
}

func size(r modelsDevRates) int64 {
	if r.Tier == nil {
		return 0
	}
	return r.Tier.Size
}
