package omp

import (
	"strings"

	"github.com/openvandra/vandra/internal/app/acpagent"
)

// ResolveModel maps an Oh My Pi ACP model option id (such as "claude-opus-4-6",
// "anthropic/claude-opus-4-6", or "openrouter/google/gemini-2.5-pro") to its
// canonical modelwire catalog (provider, model) pair.
func ResolveModel(raw string) (provider, model string) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", ""
	}
	if p, m, ok := acpagent.LookupCatalogModel(s); ok {
		return p, m
	}
	if prefix, rest, hasSlash := strings.Cut(s, "/"); hasSlash && rest != "" {
		prov := acpagent.NormalizeProviderKey(prefix)
		if acpagent.LookupProviderOffer(prov, rest) {
			return prov, rest
		}
		bare := rest[strings.LastIndexByte(rest, '/')+1:]
		for _, cand := range candidates(rest, bare) {
			if pub, canonical, ok := acpagent.LookupCatalogModel(cand); ok {
				return pub, canonical
			}
		}
		if acpagent.HasCatalogProvider(prov) && !strings.Contains(rest, "/") {
			return prov, rest
		}
	}
	if base, stripped := acpagent.StripEffortSuffix(s); stripped {
		if p, m, ok := acpagent.LookupCatalogModel(base); ok {
			return p, m
		}
	}
	return "", s
}

func candidates(rest, bare string) []string {
	out := []string{rest}
	if base, ok := acpagent.StripEffortSuffix(rest); ok {
		out = append(out, base)
	}
	if bare != rest {
		out = append(out, bare)
		if base, ok := acpagent.StripEffortSuffix(bare); ok {
			out = append(out, base)
		}
	}
	return out
}
