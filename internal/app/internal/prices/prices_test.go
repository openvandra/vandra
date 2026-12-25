package prices

import (
	"math"
	"slices"
	"testing"
	"time"
)

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

var at = time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)

func dev(t *testing.T, raw string) *Prices {
	t.Helper()
	c, err := FromModelsDev([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return New(c)
}

func priced(t *testing.T, p *Prices, provider, name string, tok Tokens) float64 {
	t.Helper()
	m, ok := p.Lookup(provider, name)
	if !ok {
		t.Fatalf("%s/%s not found", provider, name)
	}
	c, ok := m.Cost(tok, at)
	if !ok {
		t.Fatalf("%s/%s: %v unpriced", provider, name, tok)
	}
	return c.USD
}

func TestModelsDevBillsEachKindOfToken(t *testing.T) {
	p := dev(t, `{"anthropic":{"models":{"claude-x":{
		"cost":{"input":3,"output":15,"cache_read":0.3,"cache_write":3.75},"limit":{"context":200000}}}}}`)
	// Writing to the cache for an hour is twice the input price.
	got := priced(t, p, "anthropic", "claude-x-20260101", Tokens{Input: 1e6, CacheRead: 1e6, CacheWrite: 1e6, CacheWriteHour: 1e6, Output: 1e6})
	if want := 3 + 0.3 + 3.75 + 6 + 15.0; !near(got, want) {
		t.Fatalf("cost %v, want %v", got, want)
	}
	if m, _ := p.Lookup("anthropic", "claude-x"); m.Window != 200_000 {
		t.Fatalf("window %d", m.Window)
	}
	if _, ok := p.Lookup("openai", "claude-x"); ok {
		t.Fatal("found under another provider")
	}
}

func TestCacheLeftOutIsBilledAsInput(t *testing.T) {
	p := dev(t, `{"openai":{"models":{"gpt-x":{"cost":{"input":2,"output":8}}}}}`)
	if got := priced(t, p, "openai", "gpt-x", Tokens{CacheRead: 1e6, CacheWrite: 1e6, CacheWriteHour: 1e6}); !near(got, 6) {
		t.Fatalf("cost %v", got)
	}
}

func TestLongPromptsAreBilledAtTheirTier(t *testing.T) {
	// Where both are given, the tiers win: the other may name the wrong
	// size. Of the tiers a prompt is past, the largest applies, however
	// they are listed.
	p := dev(t, `{"openai":{"models":{
		"gpt-x":{"cost":{"input":1,"output":2,
			"tiers":[{"input":100,"output":200,"tier":{"type":"context","size":2000}},
			         {"input":10,"output":20,"tier":{"type":"context","size":1000}}],
			"context_over_200k":{"input":1000,"output":2000}}},
		"gpt-y":{"cost":{"input":1,"output":2,"context_over_200k":{"input":100}}}}}}`)
	if got := priced(t, p, "openai", "gpt-x", Tokens{Input: 1000, Output: 1000}); !near(got, (1000*1+1000*2)/1e6) {
		t.Fatalf("at the tier's size: %v", got)
	}
	if got := priced(t, p, "openai", "gpt-x", Tokens{Input: 1001, Output: 1000}); !near(got, (1001*10+1000*20)/1e6) {
		t.Fatalf("past the first tier: %v", got)
	}
	if got := priced(t, p, "openai", "gpt-x", Tokens{Input: 2001}); !near(got, 2001*100/1e6) {
		t.Fatalf("past the second tier: %v", got)
	}
	// A tier without an output price leaves the base one.
	if got := priced(t, p, "openai", "gpt-y", Tokens{Input: 200_001, Output: 1e6}); !near(got, 200_001*100/1e6+2) {
		t.Fatalf("over 200k: %v", got)
	}
	mx, ok := p.Lookup("openai", "gpt-x")
	if !ok {
		t.Fatal("gpt-x not found")
	}
	tiers, ok := mx.PriceTiers(at)
	if !ok || len(tiers) != 3 ||
		tiers[0] != (PriceTier{Above: 0, InputUSD: 1, OutputUSD: 2}) ||
		tiers[1] != (PriceTier{Above: 1000, InputUSD: 10, OutputUSD: 20}) ||
		tiers[2] != (PriceTier{Above: 2000, InputUSD: 100, OutputUSD: 200}) {
		t.Fatalf("gpt-x tiers: ok=%v tiers=%+v", ok, tiers)
	}
}

func TestAModelWithoutAPriceForATokenIsUnpriced(t *testing.T) {
	p := dev(t, `{"openai":{"models":{"gpt-x":{"cost":{"input":1,"output":2}},"gpt-in":{"cost":{"input":1}}}}}`)
	if m, ok := p.Lookup("openai", "gpt-in"); ok {
		t.Fatalf("a model without an output price was taken: %v", m)
	}
	r := Rate{Currency: "USD", Rules: []Rule{perM(TextIn, 1)}}
	if _, ok := r.Cost(Tokens{Input: 1, Output: 1}); ok {
		t.Fatal("output priced without a rule")
	}
	if _, ok := (Rate{Currency: "CNY", Rules: []Rule{perM(TextIn, 1)}}).Cost(Tokens{Input: 1}); ok {
		t.Fatal("another currency priced as dollars")
	}
}

// The catalog's cache writes are priced by their lifetime; one whose
// lifetime the record leaves out is not priced, as either or as nothing,
// where the model has several.
func TestCacheWritesArePricedByTheirLifetime(t *testing.T) {
	m, ok := Embedded.Lookup("anthropic", "claude-opus-5-5")
	if !ok {
		t.Fatal("not in the catalog")
	}
	cost := func(tok Tokens) (float64, bool) {
		c, ok := m.Cost(tok, at)
		return c.USD, ok
	}
	in, _ := cost(Tokens{Input: 1e6})
	minutes, _ := cost(Tokens{CacheWrite: 1e6})
	hour, _ := cost(Tokens{CacheWriteHour: 1e6})
	if in == 0 || !near(minutes, 1.25*in) || !near(hour, 2*in) {
		t.Fatalf("input %v, five minutes %v, an hour %v", in, minutes, hour)
	}
	if usd, ok := cost(Tokens{Input: 1e6, CacheWriteUnstated: 1e6}); ok {
		t.Fatalf("a write of no lifetime priced at %v", usd)
	}
	both, _ := cost(Tokens{Input: 1e6, CacheWrite: 1e6, CacheWriteHour: 1e6})
	if !near(both, in+minutes+hour) {
		t.Fatalf("together %v", both)
	}
}

func TestTheCatalogIsFirstAndModelsDevTheFallback(t *testing.T) {
	p := dev(t, `{"anthropic":{"models":{
		"claude-opus-5-5":{"family":"other","cost":{"input":1000,"output":1000}},
		"claude-x":{"family":"claude-x","cost":{"input":2,"output":4,"cache_read":0.2},"limit":{"context":1000}}}}}`)
	listed := priced(t, Embedded, "anthropic", "claude-opus-5-5", Tokens{Input: 1e6})
	if got := priced(t, p, "anthropic", "claude-opus-5-5", Tokens{Input: 1e6}); !near(got, listed) {
		t.Fatalf("listed %v, priced %v", listed, got)
	}
	m, ok := p.Lookup("anthropic", "claude-x")
	if !ok || m.Window != 1000 {
		t.Fatalf("fallback %v %v", ok, m)
	}
	c, ok := m.Cost(Tokens{Input: 1e6, CacheRead: 1e6}, at)
	if !ok || !near(c.USD, 2.2) || !near(c.Saved, 1.8) {
		t.Fatalf("fallback cost %v %v", c, ok)
	}
	if _, ok := Embedded.Lookup("anthropic", "claude-x"); ok {
		t.Fatal("found without models.dev")
	}
	if f := p.Family("claude-opus-5-5"); f != "claude-opus" {
		t.Fatalf("family %q", f)
	}
	if f := p.Family("claude-x-20260101"); f != "claude-x" {
		t.Fatalf("family %q", f)
	}
}

func TestAModelIsPricedOnlyUnderTheProviderServingIt(t *testing.T) {
	if _, ok := Embedded.Lookup("openai", "claude-opus-5-5"); ok {
		t.Fatal("found under a provider that does not serve it")
	}
	for _, c := range []struct{ provider, name string }{{"anthropic", "claude-opus-5-5"}, {"openai", "gpt-5.3-codex"}} {
		m, ok := Embedded.Lookup(c.provider, c.name)
		if !ok || m.Window == 0 {
			t.Fatalf("%s/%s: %v %v", c.provider, c.name, ok, m)
		}
		if usd := priced(t, Embedded, c.provider, c.name, Tokens{Input: 1e6, CacheRead: 1e6, Output: 1e6}); usd <= 0 {
			t.Fatalf("%s/%s: %v", c.provider, c.name, usd)
		}
	}
}

func TestOnlyModelsDevIsRead(t *testing.T) {
	if _, err := ModelsDev.Parse([]byte(`{}`)); err == nil {
		t.Error("an empty catalog was taken")
	}
	if _, err := Builtin.Parse([]byte(`{}`)); err == nil {
		t.Error("the catalog was read")
	}
}

// What pricing a request takes: from the rates of its tier, and in full,
// as for the first of a tier.
func BenchmarkCost(b *testing.B) {
	m, _ := Embedded.Lookup("anthropic", "claude-opus-5-5")
	tok := Tokens{Input: 1200, CacheRead: 80000, CacheWrite: 2000, CacheWriteHour: 500, Output: 900}
	for _, c := range []struct {
		name string
		l    *listed
	}{{"tier", m.listed}, {"assessed", &listed{model: m.listed.model, src: m.listed.src}}} {
		b.Run(c.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, ok := c.l.cost(tok, at); !ok {
					b.Fatal("unpriced")
				}
			}
		})
	}
}

// Requests priced from the rates of their tier cost what assessing them
// in full does, on each side of every threshold of the prices of the publishers whose
// models the agents run.
func TestRatesOfATierPriceAsTheCatalogDoes(t *testing.T) {
	checked := 0
	for _, m := range loaded().Models() {
		if p := m.Publisher.Key; p != "anthropic" && p != "openai" {
			continue
		}
		l := findListed(m.Publisher.Key, m.ID)
		if l == nil || l.rates == nil {
			continue
		}
		full := &listed{model: l.model, src: l.src}
		sizes := []int64{0, 1, 1000}
		for _, x := range append(slices.Clone(l.rates.in), l.rates.out...) {
			sizes = append(sizes, int64(x)-1, int64(x), int64(x)+1, 2*int64(x))
		}
		for _, in := range sizes {
			for _, out := range sizes {
				tok := Tokens{Input: max(0, in-100), CacheRead: min(in, 100), Output: out}
				want, wok := full.cost(tok, at)
				for range 2 {
					got, ok := l.cost(tok, at)
					if ok != wok || !near(got.USD, want.USD) || !near(got.Saved, want.Saved) {
						t.Fatalf("%s %v: %v %v, want %v %v", m.ID, tok, got, ok, want, wok)
					}
				}
				checked++
			}
		}
	}
	if checked == 0 {
		t.Fatal("no model has rates")
	}
}

func TestOtherPricesHaveAnotherSum(t *testing.T) {
	a := dev(t, `{"openai":{"models":{"gpt-x":{"cost":{"input":1,"output":2}}}}}`)
	b := dev(t, `{"openai":{"models":{"gpt-x":{"cost":{"input":1,"output":3}}}}}`)
	again := dev(t, `{"openai":{"models":{"gpt-x":{"cost":{"input":1,"output":2}}}}}`)
	if a.Sum() == b.Sum() || a.Sum() != again.Sum() || a.Sum() == Embedded.Sum() {
		t.Fatal("sums do not follow the prices")
	}
}

// A provider quoting several currencies is priced in dollars.
func TestAProviderOfSeveralCurrenciesIsPricedInDollars(t *testing.T) {
	if usd := priced(t, Embedded, "deepseek", "deepseek-v4-pro", Tokens{Input: 1e6, Output: 1e6}); usd <= 0 {
		t.Fatalf("cost %v", usd)
	}
}

// Under no provider, a model is priced at its publisher's prices, where
// only one of the catalog's publishers has a model of its name, a name of
// no version included.
func TestAModelOfNoProviderIsPricedByItsOnePublisher(t *testing.T) {
	p := dev(t, `{
		"openai":{"models":{"gpt-zz":{"cost":{"input":3,"output":6}},"shared-x":{"cost":{"input":1,"output":1}}}},
		"some-relay":{"models":{"gpt-zz":{"cost":{"input":9,"output":9}},"gemini-zz":{"cost":{"input":9,"output":9}}}},
		"google":{"models":{"gemini-zz":{"cost":{"input":1.5,"output":7.5}}}},
		"anthropic":{"models":{"shared-x":{"cost":{"input":1,"output":1}}}}}`)
	listed := priced(t, Embedded, "anthropic", "claude-opus-5-5", Tokens{Input: 1e6})
	if got := priced(t, p, "", "claude-opus-5-5", Tokens{Input: 1e6}); !near(got, listed) {
		t.Fatalf("catalog model by publisher %v, want %v", got, listed)
	}
	for _, name := range []string{"gpt-zz", "gpt-zz-20260101"} {
		if got := priced(t, p, "", name, Tokens{Input: 1e6}); !near(got, 3) {
			t.Fatalf("%s by publisher %v", name, got)
		}
	}
	if got := priced(t, p, "", "gemini-zz", Tokens{Input: 1e6, Output: 1e6}); !near(got, 9) {
		t.Fatalf("gemini-zz by publisher %v", got)
	}
	// Named like gemini-zz, shared-x is refused for its two publishers.
	for _, name := range []string{"shared-x", "nobody-publishes-this"} {
		if _, ok := p.Lookup("", name); ok {
			t.Errorf("%s priced without one publisher", name)
		}
	}
}

// A model the catalog has is its publisher's whoever else models.dev
// lists it under, and a short alias an agent records, as "opus", names
// no model: it is not guessed, even where one publisher alone lists it,
// as "sonnet" and "haiku" here.
func TestAModelOfNoProviderIsTheCatalogsAndAnAliasNone(t *testing.T) {
	p := dev(t, `{
		"openai":{"models":{"claude-opus-5-5":{"cost":{"input":1000,"output":1000}}}},
		"anthropic":{"models":{"opus":{"cost":{"input":1,"output":1}},"sonnet":{"cost":{"input":1,"output":1}},"haiku-20260101":{"cost":{"input":1,"output":1}}}},
		"google":{"models":{"opus":{"cost":{"input":1,"output":1}}}}}`)
	listed := priced(t, Embedded, "anthropic", "claude-opus-5-5", Tokens{Input: 1e6})
	if got := priced(t, p, "", "claude-opus-5-5", Tokens{Input: 1e6}); !near(got, listed) {
		t.Fatalf("by publisher %v, want the catalog's %v", got, listed)
	}
	for _, name := range []string{"opus", "sonnet", "haiku", "haiku-20260101"} {
		if _, ok := p.Lookup("", name); ok {
			t.Errorf("alias %s priced", name)
		}
		if _, ok := Embedded.Lookup("anthropic", name); ok {
			t.Errorf("alias %s priced under anthropic", name)
		}
	}
}
