package app

import (
	"context"
	"slices"
	"sort"

	"github.com/Bowl42/modelwire/catalog"
	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	providerCatalogQuery = "provider.catalog"
	providerResolveQuery = "provider.resolve"
	// maxAskedDialects bounds the dialects a catalog query names.
	maxAskedDialects = 16
)

type providerCatalogLister struct{ a *App }

func (q providerCatalogLister) Query(_ context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	var m apppb.ListProviderCatalog
	if err := proto.Unmarshal(args, &m); err != nil {
		return nil, invalid("malformed provider.catalog query")
	}
	if len(m.GetDialects()) > maxAskedDialects {
		return nil, invalid("a catalog query names at most 16 dialects")
	}
	var wanted []string
	for _, o := range q.a.offeredNow() {
		id := o.ID
		wanted = append(wanted, q.a.dialects(id)...)
	}
	for _, d := range m.GetDialects() {
		if knownDialect(d) {
			wanted = append(wanted, d)
		}
	}
	cat, err := modelCatalog()
	if err != nil {
		return nil, err
	}
	out := catalogFor(cat, wanted)
	q.a.mergeProviderPluginPresets(out, wanted)
	return proto.Marshal(out)
}

// catalogFor lists the catalog's providers with the sites and endpoints
// that serve some of wanted with a key, as agents send one.
func catalogFor(cat *catalog.Catalog, wanted []string) *apppb.ProviderCatalog {
	out := &apppb.ProviderCatalog{}
	keys := make([]string, 0, len(cat.Providers))
	for k := range cat.Providers {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		p := cat.Providers[k]
		cp := &apppb.CatalogProvider{Id: p.Key, Name: p.DisplayName}
		for i := range p.Sites {
			s := &p.Sites[i]
			cs := &apppb.CatalogSite{Key: s.Key, Regions: s.Regions}
			for _, e := range s.Endpoints {
				var served []string
				for _, d := range e.Dialects {
					if slices.Contains(wanted, d) && !slices.Contains(served, d) && takesKey(s.AuthFor(e, d)) {
						served = append(served, d)
					}
				}
				if len(served) == 0 {
					continue
				}
				ce := &apppb.CatalogEndpoint{Key: e.Key, BaseUrl: e.BaseURL, Dialects: served, Regions: e.Regions}
				for _, v := range e.Variables {
					ce.Variables = append(ce.Variables, v.Name)
				}
				if e.Purpose != nil {
					ce.Purpose = e.Purpose.Kind
				}
				cs.Endpoints = append(cs.Endpoints, ce)
			}
			if len(cs.Endpoints) > 0 {
				cp.Sites = append(cp.Sites, cs)
			}
		}
		if len(cp.Sites) > 0 {
			out.Providers = append(out.Providers, cp)
		}
	}
	return out
}

// takesKey says whether one of ways is an API key sent as it is, the
// only credential agents are given.
func takesKey(ways []catalog.Auth) bool {
	return slices.ContainsFunc(ways, func(a catalog.Auth) bool { return a.Kind == "bearer" || a.Kind == "header" })
}

type providerResolver struct{}

func (providerResolver) Query(_ context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	var m apppb.ResolveProvider
	if err := proto.Unmarshal(args, &m); err != nil {
		return nil, invalid("malformed provider.resolve query")
	}
	target, err := checkTarget(m.GetTarget())
	if err != nil {
		return nil, err
	}
	dialects, err := providerDialects(m.GetDialects())
	if err != nil {
		return nil, err
	}
	out := &apppb.ProviderResolution{}
	u, err := resolveTarget(target, dialects)
	if err != nil {
		out.Problems = problemsOf(err)
		out.Mode = resolvingMode(target, dialects)
		return proto.Marshal(out)
	}
	for _, d := range u.Dialects {
		r := &apppb.ResolvedDialect{Dialect: d.Name, BaseUrl: d.BaseURL, Endpoint: d.Endpoint}
		for _, c := range d.Changes {
			switch {
			case c.Added != "":
				r.Changes = append(r.Changes, "added "+c.Added)
			case c.Removed != "":
				r.Changes = append(r.Changes, "removed "+c.Removed)
			}
		}
		out.Dialects = append(out.Dialects, r)
	}
	return proto.Marshal(out)
}

// otherModes are the ways of reading a manual base URL offered when the
// one chosen does not resolve, the least changed first. Exact, which
// checks nothing, would resolve a base the dialects are not served at.
var otherModes = []apppb.BaseMode{apppb.BaseMode_BASE_MODE_CHECKED, apppb.BaseMode_BASE_MODE_ROOT, apppb.BaseMode_BASE_MODE_CORRECTED}

// resolvingMode is the first of otherModes in which manual target t
// resolves for dialects, as a relay serving dialects of several versions
// at its root does as a root and not as typed; unspecified for none.
func resolvingMode(t *apppb.ProviderTarget, dialects []string) apppb.BaseMode {
	m := t.GetManual()
	if m == nil {
		return apppb.BaseMode_BASE_MODE_UNSPECIFIED
	}
	for _, mode := range otherModes {
		if mode == m.GetMode() {
			continue
		}
		other := &apppb.ManualTarget{BaseUrl: m.GetBaseUrl(), Mode: mode, Bases: m.GetBases()}
		if _, err := resolveTarget(&apppb.ProviderTarget{Target: &apppb.ProviderTarget_Manual{Manual: other}}, dialects); err == nil {
			return mode
		}
	}
	return apppb.BaseMode_BASE_MODE_UNSPECIFIED
}
