package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/prices"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	pricesName = "prices"
	// pricesEvery is how often the prices are read again.
	pricesEvery = 24 * time.Hour
	// pricesRetry is how soon a read that failed is tried again.
	pricesRetry      = time.Hour
	pricesQuickRetry = time.Second
	// pricesTimeout bounds a normal read.
	pricesTimeout = time.Minute
	// maxPrices bounds what a source sends.
	maxPrices = 32 << 20
	// maxPricesError bounds the error published.
	maxPricesError = 1 << 10
)

// defaultSource is where prices are read until a client chooses: the
// catalog, then models.dev for the models it does not price.
const defaultSource = prices.ModelsDev

var errPriceSourceUnavailable = errors.New("price source temporarily unavailable")

func (a *App) setPriceSource(tx state.Tx, m *apppb.SetPriceSource) error {
	if !slices.Contains(prices.Sources, prices.Source(m.GetSource())) {
		return invalid("source must be one of catalog, models.dev")
	}
	row, err := pricesRow(tx)
	if err != nil {
		return err
	}
	row.Source, row.Error = m.GetSource(), ""
	if err := putPrices(tx, row); err != nil {
		return err
	}
	select {
	case a.pricesPoke <- struct{}{}:
	default:
	}
	return nil
}

// maxPriceReferences bounds the references set; maxReferenceName the
// provider name each is set for.
const (
	maxPriceReferences = 64
	maxReferenceName   = 128
)

// setPriceReference sets, or clears, the reference what the agents' own
// configurations send to provider m.Provider is priced at.
func (a *App) setPriceReference(tx state.Tx, m *apppb.SetPriceReference) error {
	name := m.GetProvider()
	if name == "" || len(name) > maxReferenceName || strings.ContainsFunc(name, unicode.IsControl) {
		return invalid("a provider is named in one line of at most 128 bytes")
	}
	ref, err := checkReference(m.GetReference())
	if err != nil {
		return err
	}
	row, err := pricesRow(tx)
	if err != nil {
		return err
	}
	if ref == nil {
		delete(row.References, name)
	} else {
		if _, ok := row.References[name]; !ok && len(row.References) >= maxPriceReferences {
			return invalid("at most 64 price references")
		}
		if row.References == nil {
			row.References = map[string]*apppb.PriceReference{}
		}
		row.References[name] = ref
	}
	if err := putPrices(tx, row); err != nil {
		return err
	}
	a.pokeLedger()
	a.pokeScan()
	return nil
}

func pricesRow(tx state.Tx) (*apppb.Prices, error) {
	row := &apppb.Prices{Source: string(defaultSource)}
	b, ok, err := tx.Get(pricesName, pricesName)
	if err != nil || !ok {
		return row, err
	}
	return row, proto.Unmarshal(b, row)
}

func putPrices(tx state.Tx, row *apppb.Prices) error {
	b, err := proto.Marshal(row)
	if err != nil {
		return err
	}
	return tx.Put(pricesName, pricesName, b)
}

// cachedPricesFirst starts with what the chosen source last sent,
// before anything is priced: the ledger, taking up its snapshot, then
// finds the prices its sums were made with rather than making them again.
func (a *App) cachedPricesFirst(ctx context.Context) {
	var row *apppb.Prices
	if a.srv.Update(ctx, func(tx state.Tx) (err error) {
		row, err = pricesRow(tx)
		return err
	}) != nil {
		return
	}
	if source := prices.Source(row.GetSource()); source != prices.Builtin {
		if c, _, err := a.cachedPrices(source); err == nil {
			a.prices.Store(prices.New(c))
		}
	}
}

// pricesLoop keeps the prices in use those of the source chosen, read
// again every pricesEvery, until ctx ends. What a source last sent is kept
// in PriceCache, to use from the start.
func (a *App) pricesLoop(ctx context.Context) {
	var from prices.Source // where what the catalog's prices are added to was read; "" for none
	var read time.Time
	for {
		var row *apppb.Prices
		if err := a.srv.Update(ctx, func(tx state.Tx) (err error) {
			row, err = pricesRow(tx)
			return err
		}); err != nil {
			return
		}
		source := prices.Source(row.GetSource())
		failed := ""
		if source == prices.Builtin {
			from, read = "", time.Time{}
			a.prices.Store(prices.Embedded)
		} else {
			if from != source {
				if c, at, err := a.cachedPrices(source); err == nil {
					from, read = source, at
					a.prices.Store(prices.New(c))
				}
			}
			if from != source || time.Since(read) >= pricesEvery {
				c, err := readPricesWithRetry(ctx, func(ctx context.Context) (prices.Catalog, error) {
					return a.readPrices(ctx, source)
				})
				if err != nil {
					failed = err.Error()
				} else {
					from, read = source, time.Now()
					a.prices.Store(prices.New(c))
				}
			}
		}
		// The endpoints' models' families are named by them.
		signal(a.providersListed)
		row.ReadMs, row.Models, row.Error = 0, int64(a.prices.Load().Count()), truncate(failed, maxPricesError)
		if from == source && source != prices.Builtin {
			row.ReadMs = read.UnixMilli()
		}
		if err := a.srv.Update(ctx, func(tx state.Tx) error {
			// A source chosen meanwhile is read next.
			now, err := pricesRow(tx)
			if err != nil || now.GetSource() != row.GetSource() {
				return err
			}
			// References set meanwhile stay.
			row.References = now.GetReferences()
			return putPrices(tx, row)
		}); err != nil {
			return
		}
		a.pokeLedger()
		a.pokeScan()
		var wait <-chan time.Time
		switch {
		case failed != "":
			wait = time.After(pricesRetry)
		case source != prices.Builtin:
			wait = time.After(time.Until(read.Add(pricesEvery)))
		}
		select {
		case <-ctx.Done():
			return
		case <-wait:
		case <-a.pricesPoke:
		}
	}
}

// cachedPrices are what source last sent, and when.
func (a *App) cachedPrices(source prices.Source) (prices.Catalog, time.Time, error) {
	path := filepath.Join(a.PriceCache, string(source)+".json")
	st, err := os.Stat(path)
	if err != nil {
		return nil, time.Time{}, err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, time.Time{}, err
	}
	c, err := source.Parse(raw)
	return c, st.ModTime(), err
}

// Give a consistently slow link one longer read before reporting a failure
// and waiting an hour. An unavailable server gets only the quick retry.
func readPricesWithRetry(ctx context.Context, read func(context.Context) (prices.Catalog, error)) (prices.Catalog, error) {
	attempt := func(timeout time.Duration) (prices.Catalog, error) {
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		return read(ctx)
	}
	c, err := attempt(pricesTimeout)
	if !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, errPriceSourceUnavailable) {
		return c, err
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(pricesQuickRetry):
		c, err = attempt(pricesTimeout)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		return c, err
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(2 * pricesQuickRetry):
		return attempt(2 * pricesTimeout)
	}
}

// readPrices reads source's prices from the web, keeping what it sent.
func (a *App) readPrices(ctx context.Context, source prices.Source) (prices.Catalog, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.priceURL(source), nil)
	if err != nil {
		return nil, err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = res.Body.Close() }()
	switch res.StatusCode {
	case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return nil, fmt.Errorf("%s answered %s: %w", source, res.Status, errPriceSourceUnavailable)
	case http.StatusOK:
	default:
		return nil, fmt.Errorf("%s answered %s", source, res.Status)
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxPrices+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxPrices {
		return nil, errors.New(string(source) + " sent more than 32 MiB")
	}
	c, err := source.Parse(raw)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(a.PriceCache, 0o700); err != nil {
		return nil, err
	}
	tmp := filepath.Join(a.PriceCache, string(source)+".tmp")
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return nil, err
	}
	return c, os.Rename(tmp, filepath.Join(a.PriceCache, string(source)+".json"))
}
