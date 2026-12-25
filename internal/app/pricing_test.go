package app

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/prices"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// priceServer publishes models.dev's prices, one model at input dollars
// per million, or fails while failing is set.
type priceServer struct {
	*httptest.Server
	input    atomic.Int64
	failing  atomic.Bool
	failOnce atomic.Bool
	reads    atomic.Int64
}

func newPriceServer(t *testing.T) *priceServer {
	s := &priceServer{}
	s.input.Store(7)
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.reads.Add(1)
		if s.failing.Load() || s.failOnce.Swap(false) {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		_, _ = w.Write([]byte(`{"anthropic":{"models":{"claude-x":{"cost":{"input":` +
			strconv.FormatInt(s.input.Load(), 10) + `,"output":1}}}}}`))
	}))
	t.Cleanup(s.Close)
	return s
}

// newPricedFixture runs an App that reads its prices from s, kept in cache.
func newPricedFixture(t *testing.T, s *priceServer, cache string) *fixture {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	store := memStore()
	g := &gate{dir: t.TempDir(), started: make(chan string, 1), release: make(chan error, 1)}
	a := New(Offered{ID: "gate", Name: "Gate", Agent: g})
	srv := openState(a, store)
	a.PriceCache = cache
	a.priceURL = func(prices.Source) string { return s.URL }
	f := &fixture{t: t, ctx: ctx, store: store, srv: srv, app: a, agent: g}
	f.start()
	return f
}

// waitPrices waits until the published row satisfies ok.
func (f *fixture) waitPrices(ok func(*apppb.Prices) bool) *apppb.Prices {
	f.t.Helper()
	for {
		row := &apppb.Prices{}
		if b, found := f.rows(pricesName)[pricesName]; found {
			if err := proto.Unmarshal(b, row); err != nil {
				f.t.Fatal(err)
			}
			if ok(row) {
				return row
			}
		}
		select {
		case <-f.ctx.Done():
			f.t.Fatalf("prices never as wanted; last %v", row)
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func (f *fixture) inputPrice() float64 {
	m, ok := f.app.prices.Load().Lookup("anthropic", "claude-x")
	if !ok {
		return 0
	}
	c, _ := m.Cost(prices.Tokens{Input: 1e6}, time.Now())
	return c.USD
}

func TestPricesAreReadFromTheSourceAndKeptForTheNextStart(t *testing.T) {
	s := newPriceServer(t)
	cache := t.TempDir()
	f := newPricedFixture(t, s, cache)
	row := f.waitPrices(func(p *apppb.Prices) bool { return p.GetReadMs() > 0 })
	if row.GetSource() != "models.dev" || row.GetModels() != int64(prices.Embedded.Count())+1 || row.GetError() != "" || f.inputPrice() != 7 {
		t.Fatalf("row %v, input %v", row, f.inputPrice())
	}
	f.stop()

	// A start within a day uses what was read, without reading again.
	s.input.Store(9)
	reads := s.reads.Load()
	g := newPricedFixture(t, s, cache)
	g.waitPrices(func(p *apppb.Prices) bool { return p.GetReadMs() > 0 })
	if g.inputPrice() != 7 || s.reads.Load() != reads {
		t.Fatalf("input %v after %d reads", g.inputPrice(), s.reads.Load()-reads)
	}
}

func TestATransientPriceReadFailureIsRetriedQuietly(t *testing.T) {
	s := newPriceServer(t)
	s.failOnce.Store(true)
	f := newPricedFixture(t, s, t.TempDir())
	row := f.waitPrices(func(p *apppb.Prices) bool { return p.GetError() != "" || p.GetReadMs() > 0 })
	if row.GetError() != "" || f.inputPrice() != 7 || s.reads.Load() != 2 {
		t.Fatalf("row %v, input %v, reads %d", row, f.inputPrice(), s.reads.Load())
	}
}

func TestSlowPriceReadCanFinishAfterTwoTimeouts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		reads := 0
		c, err := readPricesWithRetry(t.Context(), func(ctx context.Context) (prices.Catalog, error) {
			reads++
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(90 * time.Second):
				return prices.Catalog{"provider": {}}, nil
			}
		})
		if err != nil || c["provider"] == nil || reads != 3 {
			t.Fatalf("read %d times, got %v, %v", reads, c, err)
		}
	})
}

func TestPriceRetriesStopOnCancellationOrPersistentTimeout(t *testing.T) {
	for _, cancel := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			want, attempts := context.DeadlineExceeded, 3
			reads := 0
			if cancel {
				want, attempts = context.Canceled, 2
			}
			_, err := readPricesWithRetry(ctx, func(ctx context.Context) (prices.Catalog, error) {
				reads++
				if reads > attempts {
					t.Fatal("unexpected retry")
				}
				<-ctx.Done()
				if cancel && reads == 2 {
					stop()
				}
				return nil, ctx.Err()
			})
			if !errors.Is(err, want) || reads != attempts {
				t.Fatalf("read %d times, got %v", reads, err)
			}
		})
	}
}

func TestAFailedReadKeepsThePricesInUse(t *testing.T) {
	s := newPriceServer(t)
	s.failing.Store(true)
	f := newPricedFixture(t, s, t.TempDir())
	row := f.waitPrices(func(p *apppb.Prices) bool { return p.GetError() != "" })
	if row.GetReadMs() != 0 || row.GetModels() != int64(prices.Embedded.Count()) {
		t.Fatalf("row %v", row)
	}
	// Choosing again reads again.
	s.failing.Store(false)
	f.reject("invalid", "node.setPriceSource", &apppb.SetPriceSource{Source: "litellm"})
	f.must("node.setPriceSource", &apppb.SetPriceSource{Source: "models.dev"})
	f.waitPrices(func(p *apppb.Prices) bool { return p.GetSource() == "models.dev" && p.GetReadMs() > 0 })
	if f.inputPrice() != 7 {
		t.Fatalf("input %v", f.inputPrice())
	}
	f.must("node.setPriceSource", &apppb.SetPriceSource{Source: "catalog"})
	f.waitPrices(func(p *apppb.Prices) bool { return p.GetSource() == "catalog" && p.GetReadMs() == 0 })
	if f.app.prices.Load() != prices.Embedded {
		t.Fatal("the catalog alone is not in use")
	}
}

// A starting Node prices with what was read last from the first, before
// its ledger takes up the sums made with those prices.
func TestAStartUsesTheCachedPricesAtOnce(t *testing.T) {
	s := newPriceServer(t)
	cache := t.TempDir()
	f := newPricedFixture(t, s, cache)
	f.waitPrices(func(p *apppb.Prices) bool { return p.GetReadMs() > 0 })
	f.stop()

	store := memStore()
	a := New()
	openState(a, store)
	a.PriceCache = cache
	a.cachedPricesFirst(context.Background())
	g := &fixture{app: a}
	if got := g.inputPrice(); got != 7 {
		t.Fatalf("input %v before the prices loop ran", got)
	}
}
