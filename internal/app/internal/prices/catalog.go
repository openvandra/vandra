// Package prices estimates what model requests cost at the providers'
// public prices: those of modelwire's catalog, built in, and for the
// models it does not price, those models.dev publishes, where read.
package prices

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"runtime/debug"
	"slices"
	"sync"
	"time"
)

// Model is a model's prices and how much its context holds.
type Model struct {
	// Window is the most tokens its context holds; 0 if unknown.
	Window int64
	// Family is the line of models it belongs to, as "claude-opus";
	// empty if unknown.
	Family string
	listed *listed
	rate   *Rate
}

// Cost is what one request cost, in US dollars, and what reading from
// the cache cost less than reading the same prompt uncached.
type Cost struct{ USD, Saved float64 }

// PriceTier is one prompt-size tier's per-million-token input and output USD
// unit prices. Above is 0 for the base tier, or the prompt token threshold
// above which this tier applies.
type PriceTier struct {
	Above     int64
	InputUSD  float64
	OutputUSD float64
}

// PriceTiers returns m's per-million-token input and output USD prices for
// each prompt-size tier, deriving both unit prices from the same tier.
func (m *Model) PriceTiers(at time.Time) ([]PriceTier, bool) {
	if m.listed != nil {
		return m.listed.priceTiers(at)
	}
	if m.rate == nil {
		return nil, false
	}
	return m.rate.priceTiers()
}

// Cost prices t, used at at; false if a token it used has no price, or
// the record leaves the price open, as a cache write of a lifetime it
// does not say where the model has several.
func (m *Model) Cost(t Tokens, at time.Time) (Cost, bool) {
	if m.listed != nil {
		return m.listed.cost(t, at)
	}
	if m.rate == nil || t.CacheWriteUnstated > 0 {
		return Cost{}, false
	}
	usd, ok := m.rate.Cost(t)
	if !ok {
		return Cost{}, false
	}
	// What the prompt read from the cache would have cost read uncached.
	uncached := t
	uncached.Input, uncached.CacheRead = t.Input+t.CacheRead, 0
	full, _ := m.rate.Cost(uncached)
	return Cost{USD: usd, Saved: max(0, full-usd)}, true
}

// Catalog is models.dev's prices, by provider and model name.
type Catalog map[string]map[string]Model

// Source is where the prices are read from.
type Source string

const (
	// Builtin is modelwire's catalog alone.
	Builtin Source = "catalog"
	// ModelsDev is the catalog, then models.dev, read from the web, for
	// the models the catalog does not price.
	ModelsDev Source = "models.dev"
)

// Sources are those a Node can read, Builtin first.
var Sources = []Source{Builtin, ModelsDev}

// URL is where s publishes what it adds to the catalog; "" for Builtin.
func (s Source) URL() string {
	if s == ModelsDev {
		return "https://models.dev/api.json"
	}
	return ""
}

// Parse makes a catalog of what s published.
func (s Source) Parse(raw []byte) (Catalog, error) {
	if s == ModelsDev {
		return FromModelsDev(raw)
	}
	return nil, fmt.Errorf("prices: %q publishes nothing to read", s)
}

// maxFound bounds the lookups remembered.
const maxFound = 4096

// named is a model's name under a provider.
type named struct{ provider, name string }

// Prices are the catalog's prices, then those of dev.
type Prices struct {
	dev Catalog
	sum [32]byte
	// families are dev's models' families, by name, of the first
	// provider by name that has one.
	families map[string]string
	mu       sync.Mutex
	// found are lookups made, by provider and name; nil for none found.
	found map[named]*Model
}

// New makes the prices of the catalog, then of dev, which may be nil.
func New(dev Catalog) *Prices {
	type priced struct {
		Rate   *Rate
		Window int64
		Family string
	}
	all := map[string]map[string]priced{}
	for provider, ms := range dev {
		all[provider] = map[string]priced{}
		for name, m := range ms {
			all[provider][name] = priced{m.rate, m.Window, m.Family}
		}
	}
	b, _ := json.Marshal(all)
	p := &Prices{dev: dev, sum: sha256.Sum256(append([]byte(catalogVersion()+"\x00"), b...)), families: map[string]string{}, found: map[named]*Model{}}
	for _, provider := range slices.Sorted(maps.Keys(dev)) {
		for name, m := range dev[provider] {
			if _, ok := p.families[name]; !ok && m.Family != "" {
				p.families[name] = m.Family
			}
		}
	}
	return p
}

// Embedded are the catalog's prices alone.
var Embedded = New(nil)

// Sum identifies p by its content: the same prices read again have the
// same sum.
func (p *Prices) Sum() [32]byte { return p.sum }

// Count is how many models p prices.
func (p *Prices) Count() int {
	n := listedCount()
	for _, ms := range p.dev {
		n += len(ms)
	}
	return n
}

// dated is a model name's release date suffix, as in "claude-x-20250101".
var dated = regexp.MustCompile(`-\d{8}$`)

// aliases are the names agents record for a family's latest model.
var aliases = []string{"opus", "sonnet", "haiku"}

// Lookup finds provider's model, by its name or the name without a date:
// as the catalog lists it, by id, alias or retired id, under the provider
// that serves it, else as models.dev does. Under no provider, it is its
// publisher's, where only one publishes a model of that name.
func (p *Prices) Lookup(provider, name string) (*Model, bool) {
	key := named{provider, name}
	p.mu.Lock()
	m, ok := p.found[key]
	p.mu.Unlock()
	if !ok {
		m = p.lookup(provider, name)
		p.mu.Lock()
		if len(p.found) >= maxFound {
			clear(p.found)
		}
		p.found[key] = m
		p.mu.Unlock()
	}
	return m, m != nil
}

func (p *Prices) lookup(provider, name string) *Model {
	short := dated.ReplaceAllString(name, "")
	if provider == "" {
		if provider = p.publisher(name, short); provider == "" {
			return nil
		}
	}
	dev, ok := p.dev[provider][name]
	if !ok {
		dev, ok = p.dev[provider][short]
	}
	l := findListed(provider, name)
	if l == nil {
		l = findListed(provider, short)
	}
	switch {
	case l != nil:
		w := l.window
		if w == 0 {
			w = dev.Window
		}
		return &Model{Window: w, Family: l.family, listed: l}
	case ok:
		return &dev
	}
	return nil
}

// Family is the family of the model name names, by its name or the name
// without a date: the catalog's, else that of models.dev under any
// provider; empty if none is known.
func (p *Prices) Family(name string) string {
	for _, n := range []string{name, dated.ReplaceAllString(name, "")} {
		if f := listedFamily(n); f != "" {
			return f
		}
	}
	for _, n := range []string{name, dated.ReplaceAllString(name, "")} {
		if f := p.families[n]; f != "" {
			return f
		}
	}
	return ""
}

// catalogVersion names the catalog built in, so that sums made with
// another are told apart.
func catalogVersion() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	for _, d := range info.Deps {
		if d.Path == "github.com/Bowl42/modelwire" {
			return d.Version + d.Sum
		}
	}
	return ""
}

func (c Catalog) put(provider, name string, m Model) {
	if c[provider] == nil {
		c[provider] = map[string]Model{}
	}
	c[provider][name] = m
}

// perM is a price per million tokens.
func perM(m Meter, per float64, when ...Clause) Rule {
	return Rule{Meter: m, When: when, Per: per, PerN: 1_000_000}
}

func over(n int64) Clause { return Clause{Attr: ContextTokens, Op: ">", Num: n} }

// publisher is the provider that publishes the model name, or short,
// names: as the catalog says, else the one of the catalog's publishers
// models.dev lists it under; "" for none or several, and for an alias,
// as "opus", which names whichever model is latest.
func (p *Prices) publisher(name, short string) string {
	for _, n := range []string{name, short} {
		if k := listedPublisher(n); k != "" {
			return k
		}
	}
	if slices.Contains(aliases, short) {
		return ""
	}
	found := ""
	for _, k := range publishers() {
		_, ok := p.dev[k][name]
		if _, okShort := p.dev[k][short]; !ok && !okShort {
			continue
		}
		if found != "" {
			return ""
		}
		found = k
	}
	return found
}
