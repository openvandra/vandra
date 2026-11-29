package app

import (
	"math"
	"strconv"
	"testing"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"github.com/Bowl42/vandra/internal/app/internal/prices"
)

// rows are a session's "model-calls" rows other than its sum, by id.
func modelCallRows(t *testing.T, f *fixture) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	for after := uint64(0); ; {
		page, err := f.srv.Read(f.ctx, modelCallsOf(sid), after, 256, 4<<20)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range page.Rows {
			after = e.Version
			if !e.Deleted && e.ID != modelCallsSum {
				out[e.ID] = true
			}
		}
		if !page.More {
			return out
		}
	}
}

// A session's requests are kept one by one up to the bound, the oldest
// going first, while the sum counts every request once; taken up again
// after a restart, a request seen again still counts once, and a rewritten
// transcript leaves nothing behind.
func TestModelCallsAreBoundedAndCountedOnce(t *testing.T) {
	f := newFixture(t)
	c := newModelCalls()
	extra := 3
	for i := range maxModelCalls + extra {
		it := usageItem("usage:"+strconv.Itoa(i), 0.5)
		c.add(it)
		c.add(it)
	}
	save := func(c *modelCalls) {
		if err := f.srv.Update(f.ctx, func(tx state.Tx) error { return c.save(tx, sid) }); err != nil {
			t.Fatal(err)
		}
	}
	save(c)
	rows := modelCallRows(t, f)
	if len(rows) != maxModelCalls || rows[turnID(int64(extra))] || !rows[turnID(int64(extra+1))] || !rows[turnID(int64(maxModelCalls+extra))] {
		t.Fatalf("%d rows kept", len(rows))
	}
	sum := c.sum.GetUsage()
	if sum.GetRequests() != int64(maxModelCalls+extra) || math.Abs(sum.GetCost()-0.5*float64(maxModelCalls+extra)) > 1e-6 {
		t.Fatalf("sum %v", sum)
	}

	again, err := f.app.loadModelCalls(f.ctx, sid)
	if err != nil {
		t.Fatal(err)
	}
	again.add(usageItem("usage:"+strconv.Itoa(maxModelCalls), 0.5))
	// An unpriced request has no cost.
	unpriced := usageItem("usage:new", 0.5)
	unpriced.GetUsage().Priced, unpriced.GetUsage().Cost = false, 0
	again.add(unpriced)
	save(again)
	got := again.sum.GetUsage()
	if got.GetRequests() != sum.GetRequests()+1 || got.GetUnpriced() != 1 || math.Abs(got.GetCost()-sum.GetCost()) > 1e-6 {
		t.Fatalf("after a restart %v", got)
	}
	if rows := modelCallRows(t, f); len(rows) != maxModelCalls || rows[turnID(int64(extra+1))] {
		t.Fatalf("%d rows after a restart", len(rows))
	}

	again.reset()
	save(again)
	if rows := modelCallRows(t, f); len(rows) != 0 || again.sum.GetUsage().GetRequests() != 0 {
		t.Fatalf("%d rows after a rewrite", len(rows))
	}
}

// What a request saved by reading its prompt from the cache is what the
// same prompt read uncached would have cost more.
func TestUsageSaysWhatTheCacheSaved(t *testing.T) {
	c, err := prices.FromModelsDev([]byte(`{"anthropic":{"models":{"claude-x":{"cost":{"input":2,"output":1,"cache_read":0.2},"limit":{"context":1000}}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	item := &apppb.Usage{}
	priceUsage(item, Usage{Provider: "anthropic", Model: "claude-x", Tokens: Tokens{Input: 1_000_000, CacheRead: 9_000_000}}, prices.New(c), turnPrice{})
	if !item.GetPriced() || math.Abs(item.GetCost()-3.8) > 1e-9 || math.Abs(item.GetSaved()-16.2) > 1e-9 || item.GetWindow() != 1000 {
		t.Fatalf("usage %v", item)
	}
	unpriced := &apppb.Usage{}
	priceUsage(unpriced, Usage{Provider: "anthropic", Model: "claude-x", Tokens: Tokens{CacheRead: 9}, Unpriced: true}, prices.New(c), turnPrice{})
	if unpriced.GetSaved() != 0 || unpriced.GetPriced() {
		t.Fatalf("billed another way %v", unpriced)
	}
}
