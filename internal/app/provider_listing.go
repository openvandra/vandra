package app

import (
	"cmp"
	"context"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Bowl42/modelwire/neutral"
	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	providerRefreshModelsCommand = "provider.refreshModels"
	// listEvery is how often an endpoint's models are listed again.
	listEvery = 1 * time.Hour
	// listRetry is how soon a listing that failed is tried again.
	listRetry = 10 * time.Minute
	// maxRefreshParallel bounds concurrent upstream /models requests on Refresh all.
	maxRefreshParallel = 4
)

// keepListed carries the models old listed for p's dialects over to p,
// its new version, while its target and key are the same; otherwise, or
// for a dialect old was not used through, they are listed again soon.
func (a *App) keepListed(p, old *apppb.Provider, keyChanged bool) {
	if old == nil || old.GetKind() != p.GetKind() || !proto.Equal(old.GetTarget(), p.GetTarget()) {
		signal(a.providersListed)
		return
	}
	for _, d := range p.GetDialects() {
		if l, ok := old.GetListed()[d]; ok {
			if p.Listed == nil {
				p.Listed = map[string]*apppb.ModelIds{}
			}
			p.Listed[d] = l
		}
	}
	p.ListedMs = old.GetListedMs()
	if len(old.GetModelMeta()) > 0 {
		p.ModelMeta = maps.Clone(old.GetModelMeta())
	}
	if keyChanged || !slices.Equal(old.GetDialects(), p.GetDialects()) {
		p.ListedMs = 0
		signal(a.providersListed)
	}
}

// listingLoop keeps the models each endpoint lists, asking again
// every listEvery, sooner after a failure or a change, until ctx ends.
func (a *App) listingLoop(ctx context.Context) {
	failed := map[string]time.Time{}
	due := time.NewTimer(0)
	defer due.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-due.C:
		case <-a.providersListed:
		}
		due.Reset(a.listDue(ctx, failed))
	}
}

// endpointsRead runs, in tests, between reading the endpoints due and
// listing them.
var endpointsRead = func() {}

// listDue lists the endpoints due, and says how long until the next is.
func (a *App) listDue(ctx context.Context, failed map[string]time.Time) time.Duration {
	var endpoints []*apppb.Provider
	if err := a.eachEntity(ctx, providers, func(b []byte) {
		p := &apppb.Provider{}
		if proto.Unmarshal(b, p) == nil && p.GetKind() == apppb.ProviderKind_PROVIDER_KIND_ENDPOINT {
			endpoints = append(endpoints, p)
		}
	}); err != nil {
		return listRetry
	}
	a.refreshFamilies(ctx, endpoints)
	endpointsRead()
	next := listEvery
	for _, p := range endpoints {
		now := time.Now()
		at := time.UnixMilli(p.GetListedMs()).Add(listEvery)
		if f, ok := failed[p.GetId()]; ok && f.Add(listRetry).After(now) {
			next = min(next, f.Add(listRetry).Sub(now))
			continue
		}
		if p.GetListedMs() != 0 && at.After(now) {
			next = min(next, at.Sub(now))
			continue
		}
		if a.listEndpoint(ctx, p) {
			delete(failed, p.GetId())
		} else {
			failed[p.GetId()] = now
			next = min(next, listRetry)
		}
	}
	for id := range failed {
		if !slices.ContainsFunc(endpoints, func(p *apppb.Provider) bool { return p.GetId() == id }) {
			delete(failed, id)
		}
	}
	return next
}

func unionListedIDs(listed map[string]*apppb.ModelIds) map[string]bool {
	out := map[string]bool{}
	for _, list := range listed {
		for _, id := range list.GetIds() {
			out[id] = true
		}
	}
	return out
}

// listEndpoint lists the models of endpoint p, as it is now, for each of
// its dialects and keeps them, unless it changed meanwhile; a dialect
// whose list fails keeps what it last listed.
func (a *App) listEndpoint(ctx context.Context, p *apppb.Provider) bool {
	_, ok := a.listEndpointResult(ctx, p)
	return ok
}

func (a *App) listEndpointResult(ctx context.Context, p *apppb.Provider) (*apppb.ProviderModelRefresh, bool) {
	res := &apppb.ProviderModelRefresh{
		Id:     p.GetId(),
		Name:   p.GetName(),
		Errors: map[string]string{},
	}
	p, secret, err := a.endpointKey(ctx, p.GetId())
	if err != nil || p == nil {
		res.Errors["endpoint"] = "provider or key unavailable"
		return res, false
	}
	res.Name = p.GetName()
	u, err := resolveTarget(p.GetTarget(), p.GetDialects())
	if err != nil {
		slog.Info("a provider's target no longer resolves", "provider", p.GetName(), "err", err)
		res.Errors["target"] = err.Error()
		return res, false
	}
	hadBefore := p.GetListedMs() > 0
	before := unionListedIDs(p.GetListed())

	c, cancel := context.WithTimeout(ctx, modelsTimeout)
	defer cancel()
	got, observed, failed := listDialects(c, u, p.GetDialects(), secret)
	for d, err := range failed {
		slog.Info("listing a provider's models failed", "provider", p.GetName(), "dialect", d, "err", err)
		res.Errors[d] = err.Error()
	}
	ok := len(failed) == 0
	var finalListed map[string]*apppb.ModelIds
	err = a.srv.Update(ctx, func(tx state.Tx) error {
		now, err := loadProvider(tx, p.GetId())
		if isNotFound(err) || err == nil && (!proto.Equal(now.GetTarget(), p.GetTarget()) || !slices.Equal(now.GetDialects(), p.GetDialects())) {
			return nil
		}
		if err != nil {
			return err
		}
		listed := map[string]*apppb.ModelIds{}
		for _, d := range p.GetDialects() {
			if ids, ok := got[d]; ok {
				listed[d] = &apppb.ModelIds{Ids: ids}
			} else if was, ok := now.GetListed()[d]; ok {
				listed[d] = was
			}
		}
		now.Listed = listed
		finalListed = listed
		a.setFamiliesAndMeta(now, observed)
		if ok {
			now.ListedMs = time.Now().UnixMilli()
		}
		b, err := proto.Marshal(now)
		if err != nil {
			return err
		}
		return tx.Put(providers, now.GetId(), b)
	})
	if err != nil {
		res.Errors["store"] = err.Error()
		return res, false
	}
	after := unionListedIDs(finalListed)
	res.Count = int32(len(after))
	if hadBefore && len(got) > 0 {
		for id := range after {
			if !before[id] {
				res.Added = append(res.Added, id)
			}
		}
		for id := range before {
			if !after[id] {
				res.Removed = append(res.Removed, id)
			}
		}
		slices.Sort(res.Added)
		slices.Sort(res.Removed)
	}
	if len(res.Errors) == 0 {
		res.Errors = nil
	}
	return res, ok
}

type providerModelsRefresher struct{ a *App }

func (q providerModelsRefresher) Query(ctx context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	var m apppb.RefreshProviderModels
	if err := proto.Unmarshal(args, &m); err != nil {
		return nil, invalid("malformed provider.refreshModels payload")
	}
	id := strings.TrimSpace(m.GetId())
	var targets []*apppb.Provider
	if id != "" {
		if !validID(id) {
			return nil, invalid("provider id must be 26 lowercase base32 characters")
		}
		var found *apppb.Provider
		if err := q.a.srv.Update(ctx, func(tx state.Tx) error {
			p, err := loadProvider(tx, id)
			if err != nil {
				return err
			}
			if p.GetKind() != apppb.ProviderKind_PROVIDER_KIND_ENDPOINT {
				return invalid("only endpoint providers list upstream models")
			}
			found = p
			return nil
		}); err != nil {
			return nil, err
		}
		targets = []*apppb.Provider{found}
	} else {
		if err := q.a.eachEntity(ctx, providers, func(b []byte) {
			p := &apppb.Provider{}
			if proto.Unmarshal(b, p) == nil && p.GetKind() == apppb.ProviderKind_PROVIDER_KIND_ENDPOINT {
				targets = append(targets, p)
			}
		}); err != nil {
			return nil, err
		}
		slices.SortFunc(targets, func(x, y *apppb.Provider) int {
			if c := cmp.Compare(x.GetName(), y.GetName()); c != 0 {
				return c
			}
			return cmp.Compare(x.GetId(), y.GetId())
		})
	}

	results := make([]*apppb.ProviderModelRefresh, len(targets))
	if len(targets) == 0 {
		return proto.Marshal(&apppb.RefreshedProviderModels{Results: results})
	}
	sem := q.a.refreshSem
	if sem == nil {
		sem = make(chan struct{}, maxRefreshParallel)
	}
	var next atomic.Int64
	workers := min(maxRefreshParallel, len(targets))
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				idx := int(next.Add(1) - 1)
				if idx >= len(targets) {
					return
				}
				prov := targets[idx]
				if err := ctx.Err(); err != nil {
					results[idx] = &apppb.ProviderModelRefresh{
						Id:     prov.GetId(),
						Name:   prov.GetName(),
						Errors: map[string]string{"context": err.Error()},
					}
					continue
				}
				select {
				case sem <- struct{}{}:
					results[idx], _ = q.a.listEndpointResult(ctx, prov)
					<-sem
				case <-ctx.Done():
					results[idx] = &apppb.ProviderModelRefresh{
						Id:     prov.GetId(),
						Name:   prov.GetName(),
						Errors: map[string]string{"context": ctx.Err().Error()},
					}
				}
			}
		}()
	}
	wg.Wait()
	return proto.Marshal(&apppb.RefreshedProviderModels{Results: results})
}

// setFamilies names the family and refreshes catalog metadata of each model
// p offers or lists, where known.
func (a *App) setFamilies(p *apppb.Provider) {
	a.setFamiliesAndMeta(p, nil)
}

func (a *App) setFamiliesAndMeta(p *apppb.Provider, observed map[string]neutral.ModelInfo) {
	c := a.prices.Load()
	p.Families = nil
	var allIDs []string
	for _, list := range slices.Concat(slices.Collect(maps.Values(p.GetModels())), slices.Collect(maps.Values(p.GetListed()))) {
		for _, id := range list.GetIds() {
			allIDs = append(allIDs, id)
			if f := c.Family(id); f != "" {
				if p.Families == nil {
					p.Families = map[string]string{}
				}
				p.Families[id] = truncate(f, maxModelText)
			}
		}
	}
	cat, _ := modelCatalog()
	p.ModelMeta = buildModelMeta(allIDs, p.GetModelMeta(), observed, p.GetTarget().GetCatalog().GetProvider(), cat, c)
}

func modelMetaEqual(a, b map[string]*apppb.ProviderModelMeta) bool {
	if len(a) != len(b) {
		return false
	}
	for k, va := range a {
		vb, ok := b[k]
		if !ok || !proto.Equal(va, vb) {
			return false
		}
	}
	return true
}

// refreshFamilies names the families and metadata of endpoints' models again
// where the catalog or prices in use name them otherwise, as when the Node
// starts or the prices change.
func (a *App) refreshFamilies(ctx context.Context, endpoints []*apppb.Provider) {
	for _, p := range endpoints {
		was := p.GetFamilies()
		wasMeta := p.GetModelMeta()
		if a.setFamilies(p); maps.Equal(was, p.GetFamilies()) && modelMetaEqual(wasMeta, p.GetModelMeta()) {
			continue
		}
		err := a.srv.Update(ctx, func(tx state.Tx) error {
			now, err := loadProvider(tx, p.GetId())
			if isNotFound(err) {
				return nil
			}
			if err != nil {
				return err
			}
			a.setFamilies(now)
			b, err := proto.Marshal(now)
			if err != nil {
				return err
			}
			return tx.Put(providers, now.GetId(), b)
		})
		if err != nil {
			slog.Info("naming a provider's model families failed", "provider", p.GetName(), "err", err)
		}
	}
}
