package app

import (
	"context"
	"log/slog"
	"maps"
	"slices"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	// listEvery is how often an endpoint's models are listed again.
	listEvery = 6 * time.Hour
	// listRetry is how soon a listing that failed is tried again.
	listRetry = 10 * time.Minute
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

// listEndpoint lists the models of endpoint p, as it is now, for each of
// its dialects and keeps them, unless it changed meanwhile; a dialect
// whose list fails keeps what it last listed.
func (a *App) listEndpoint(ctx context.Context, p *apppb.Provider) bool {
	p, secret, err := a.endpointKey(ctx, p.GetId())
	if err != nil || p == nil {
		return false
	}
	u, err := resolveTarget(p.GetTarget(), p.GetDialects())
	if err != nil {
		slog.Info("a provider's target no longer resolves", "provider", p.GetName(), "err", err)
		return false
	}
	c, cancel := context.WithTimeout(ctx, modelsTimeout)
	defer cancel()
	var got map[string][]string
	var failed map[string]error
	listDialectsSet := p.GetDialects()
	if ids, okPlugin := a.providerPluginModels(c, p.GetId(), true); okPlugin {
		if ds := a.providerPluginDialectsFor(p.GetId()); len(ds) > 0 {
			listDialectsSet = ds
		}
		got = make(map[string][]string, len(listDialectsSet))
		for _, d := range listDialectsSet {
			got[d] = ids
		}
	} else if a.providerPluginConfigured() {
		return false
	} else {
		got, failed = listDialects(c, u, p.GetDialects(), secret)
	}
	for d, err := range failed {
		slog.Info("listing a provider's models failed", "provider", p.GetName(), "dialect", d, "err", err)
	}
	ok := len(failed) == 0
	err = a.srv.Update(ctx, func(tx state.Tx) error {
		now, err := loadProvider(tx, p.GetId())
		if isNotFound(err) || err == nil && (!proto.Equal(now.GetTarget(), p.GetTarget()) || !slices.Equal(now.GetDialects(), p.GetDialects())) {
			return nil
		}
		if err != nil {
			return err
		}
		listed := map[string]*apppb.ModelIds{}
		for _, d := range listDialectsSet {
			if ids, ok := got[d]; ok {
				listed[d] = &apppb.ModelIds{Ids: ids}
			} else if was, ok := now.GetListed()[d]; ok {
				listed[d] = was
			}
		}
		now.Listed = listed
		a.setFamilies(now)
		if ok {
			now.ListedMs = time.Now().UnixMilli()
		}
		b, err := proto.Marshal(now)
		if err != nil {
			return err
		}
		return tx.Put(providers, now.GetId(), b)
	})
	return ok && err == nil
}

// setFamilies names the family of each model p offers or lists, where the
// prices know it.
func (a *App) setFamilies(p *apppb.Provider) {
	c := a.prices.Load()
	p.Families = nil
	for _, list := range slices.Concat(slices.Collect(maps.Values(p.GetModels())), slices.Collect(maps.Values(p.GetListed()))) {
		for _, id := range list.GetIds() {
			if f := c.Family(id); f != "" {
				if p.Families == nil {
					p.Families = map[string]string{}
				}
				p.Families[id] = truncate(f, maxModelText)
			}
		}
	}
}

// refreshFamilies names the families of endpoints' models again where the
// prices in use name them otherwise, as when the Node starts or the prices
// change.
func (a *App) refreshFamilies(ctx context.Context, endpoints []*apppb.Provider) {
	for _, p := range endpoints {
		was := p.GetFamilies()
		if a.setFamilies(p); maps.Equal(was, p.GetFamilies()) {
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
