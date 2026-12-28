package app

// Remove this conversion before the first public release.

import (
	"context"
	"log/slog"
	"slices"

	"github.com/Bowl42/modelwire/upstream"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

const (
	lMessages  = "anthropic.messages"
	lResponses = "openai.responses"
	lChat      = "openai.chat_completions"
)

// legacyEndpoint is what an endpoint kept before providers were targets
// held: a base URL for each of the two APIs, and the models chosen for each.
type legacyEndpoint struct {
	anthropic, openai             string
	anthropicModels, openaiModels []string
}

// readLegacyEndpoint reads the fields a provider kept before it had a
// target, now unknown to it; ok is false where it has none of them.
func readLegacyEndpoint(p *apppb.Provider) (legacyEndpoint, bool) {
	var l legacyEndpoint
	b := []byte(p.ProtoReflect().GetUnknown())
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return l, false
		}
		b = b[n:]
		if typ != protowire.BytesType {
			if n = protowire.ConsumeFieldValue(num, typ, b); n < 0 {
				return l, false
			}
			b = b[n:]
			continue
		}
		v, n := protowire.ConsumeBytes(b)
		if n < 0 {
			return l, false
		}
		b = b[n:]
		switch num {
		case 4:
			l.anthropic = string(v)
		case 5:
			l.openai = string(v)
		case 12:
			l.anthropicModels = append(l.anthropicModels, string(v))
		case 13:
			l.openaiModels = append(l.openaiModels, string(v))
		}
	}
	return l, l.anthropic != "" || l.openai != ""
}

// legacyTarget is the target an old endpoint's URLs describe, and the
// dialects it is used through: the catalog's provider where every URL is
// one of its endpoints, else a relay read as typed. ok is false where no
// target of them resolves.
func legacyTarget(l legacyEndpoint) (*apppb.ProviderTarget, []string, bool) {
	var dialects []string
	urls := map[string]string{}
	if l.anthropic != "" {
		dialects = append(dialects, lMessages)
		urls[lMessages] = l.anthropic
	}
	if l.openai != "" {
		dialects = append(dialects, lResponses, lChat)
		urls[lResponses], urls[lChat] = l.openai, l.openai
	}
	if c, ok := legacyCatalogTarget(l); ok {
		t := &apppb.ProviderTarget{Target: &apppb.ProviderTarget_Catalog{Catalog: c}}
		if served := servedOf(t, dialects); len(served) > 0 {
			// Endpoints of dialects not used, as a files API's, go.
			for d := range c.Endpoints {
				if !slices.Contains(served, d) {
					delete(c.Endpoints, d)
				}
			}
			return t, served, true
		}
	}
	m := &apppb.ManualTarget{BaseUrl: urls[dialects[0]], Mode: apppb.BaseMode_BASE_MODE_EXACT}
	for _, d := range dialects[1:] {
		if urls[d] != m.BaseUrl {
			if m.Bases == nil {
				m.Bases = map[string]*apppb.DialectBase{}
			}
			m.Bases[d] = &apppb.DialectBase{BaseUrl: urls[d], Mode: apppb.BaseMode_BASE_MODE_EXACT}
		}
	}
	t := &apppb.ProviderTarget{Target: &apppb.ProviderTarget_Manual{Manual: m}}
	served := servedOf(t, dialects)
	return t, served, len(served) > 0
}

// legacyCatalogTarget is the catalog target both of l's URLs belong to,
// if they belong to one provider's site.
func legacyCatalogTarget(l legacyEndpoint) (*apppb.CatalogTarget, bool) {
	cat, err := modelCatalog()
	if err != nil {
		return nil, false
	}
	var found *upstream.CatalogTarget
	for _, u := range []string{l.anthropic, l.openai} {
		if u == "" {
			continue
		}
		ms, err := upstream.Lookup(cat, u)
		if err != nil || len(ms) == 0 || len(ms[0].Missing) > 0 {
			return nil, false
		}
		t := ms[0].Target
		if found == nil {
			found = &t
			continue
		}
		if found.Provider != t.Provider || found.Site != t.Site || found.Region != t.Region {
			return nil, false
		}
		for d, e := range t.Endpoints {
			if found.Endpoints == nil {
				found.Endpoints = map[string]string{}
			}
			found.Endpoints[d] = e
		}
	}
	if found == nil {
		return nil, false
	}
	return catalogTargetOf(*found), true
}

// servedOf are those of dialects t resolves for, each tried alone.
func servedOf(t *apppb.ProviderTarget, dialects []string) []string {
	var served []string
	for _, d := range dialects {
		if _, err := resolveTarget(t, []string{d}); err == nil {
			served = append(served, d)
		}
	}
	if len(served) > 0 {
		if _, err := resolveTarget(t, served); err != nil {
			return nil
		}
	}
	return served
}

// convertLegacyProviders upgrades stored endpoints kept before targets or
// explicit model_mode were introduced, keeping their keys and models.
func (a *App) convertLegacyProviders(ctx context.Context) error {
	var legacyTargets, missingMode []*apppb.Provider
	if err := a.eachEntity(ctx, providers, func(b []byte) {
		p := &apppb.Provider{}
		if proto.Unmarshal(b, p) != nil || p.GetKind() != apppb.ProviderKind_PROVIDER_KIND_ENDPOINT {
			return
		}
		if p.GetTarget() == nil {
			legacyTargets = append(legacyTargets, p)
		} else if p.GetModelMode() == apppb.ProviderModelMode_PROVIDER_MODEL_MODE_UNSPECIFIED {
			missingMode = append(missingMode, p)
		}
	}); err != nil {
		return err
	}
	for _, p := range legacyTargets {
		l, ok := readLegacyEndpoint(p)
		if !ok {
			continue
		}
		t, dialects, ok := legacyTarget(l)
		if ok {
			if _, err := checkTarget(t); err != nil {
				ok = false
			}
		}
		if !ok {
			slog.Info("a provider kept before targets could not be converted", "provider", p.GetName())
			continue
		}
		next := proto.CloneOf(p)
		next.ProtoReflect().SetUnknown(nil)
		next.Target, next.Dialects = t, dialects
		for _, d := range dialects {
			ids := l.openaiModels
			if d == lMessages {
				ids = l.anthropicModels
			}
			if len(ids) > 0 {
				if next.Models == nil {
					next.Models = map[string]*apppb.ModelIds{}
				}
				next.Models[d] = &apppb.ModelIds{Ids: ids}
			}
		}
		if next.GetModelMode() == apppb.ProviderModelMode_PROVIDER_MODEL_MODE_UNSPECIFIED {
			next.ModelMode = inferredLegacyModelMode(next)
		}
		b, err := proto.Marshal(next)
		if err != nil {
			return err
		}
		if err := a.srv.Update(ctx, func(tx state.Tx) error { return tx.Put(providers, p.GetId(), b) }); err != nil {
			return err
		}
	}
	for _, p := range missingMode {
		next := proto.CloneOf(p)
		next.ModelMode = inferredLegacyModelMode(next)
		b, err := proto.Marshal(next)
		if err != nil {
			return err
		}
		if err := a.srv.Update(ctx, func(tx state.Tx) error { return tx.Put(providers, p.GetId(), b) }); err != nil {
			return err
		}
	}
	return nil
}

func inferredLegacyModelMode(p *apppb.Provider) apppb.ProviderModelMode {
	if len(p.GetModelPatterns()) > 0 {
		return apppb.ProviderModelMode_PROVIDER_MODEL_MODE_PICKED
	}
	for _, list := range p.GetModels() {
		if len(list.GetIds()) > 0 {
			return apppb.ProviderModelMode_PROVIDER_MODEL_MODE_PICKED
		}
	}
	return apppb.ProviderModelMode_PROVIDER_MODEL_MODE_ALL
}
