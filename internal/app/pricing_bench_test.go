package app

import (
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"github.com/Bowl42/vandra/internal/app/internal/prices"
)

// Pricing the calls of a long ledger: many models' calls of every size,
// on both sides of their long-prompt thresholds.
func BenchmarkPriceCall(b *testing.B) {
	at := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	var calls []Usage
	for i := range 1024 {
		n := int64(i * 397)
		u := Usage{Provider: "anthropic", Model: "claude-opus-5-5", At: at.Add(time.Duration(i) * time.Minute),
			Tokens: Tokens{Input: 100 + n%5000, CacheRead: n, CacheWrite: n % 3000, CacheWriteHour: n % 7, Output: 50 + n%2000}}
		if i%2 == 1 {
			// The catalog prices no cache write of OpenAI's models.
			u.Provider, u.Model, u.Tokens.CacheWrite, u.Tokens.CacheWriteHour = "openai", "gpt-5.5", 0, 0
		}
		calls = append(calls, u)
	}
	b.ReportAllocs()
	i := 0
	for b.Loop() {
		var item apppb.Usage
		priceUsage(&item, calls[i%len(calls)], prices.Embedded, turnPrice{})
		if !item.Priced {
			b.Fatalf("unpriced: %v", calls[i%len(calls)])
		}
		i++
	}
}
