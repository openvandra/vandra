package acpagent

import (
	"log/slog"
	"strings"
	"sync"

	"github.com/Bowl42/modelwire/catalog"
	"github.com/Bowl42/modelwire/catalog/embedded"
)

var embeddedCatalog = sync.OnceValue(func() *catalog.Catalog {
	c, err := embedded.Catalog()
	if err != nil {
		slog.Error("acpagent: embedded modelwire catalog did not load", "err", err)
		return nil
	}
	return c
})

// LookupCatalogModel looks up id (or its dotted-version equivalent such as
// claude-opus-4.6 -> claude-opus-4-6) in modelwire's embedded catalog and
// returns its canonical publisher key and matched model id.
func LookupCatalogModel(id string) (provider, model string, ok bool) {
	c := embeddedCatalog()
	if c == nil || id == "" {
		return "", "", false
	}
	candidates := []string{id}
	if lower := strings.ToLower(id); lower != id {
		candidates = append(candidates, lower)
	}
	if dashed := dottedToDashedVersion(strings.ToLower(id)); dashed != "" && dashed != strings.ToLower(id) {
		candidates = append(candidates, dashed)
	}
	for _, cand := range candidates {
		if m, found := c.Model(cand); found && m.Publisher != nil {
			return m.Publisher.Key, cand, true
		}
		if m, _, found := c.Legacy(cand); found && m.Publisher != nil {
			return m.Publisher.Key, cand, true
		}
	}
	return "", "", false
}

// HasCatalogProvider reports whether key names a provider in modelwire's
// embedded catalog.
func HasCatalogProvider(key string) bool {
	c := embeddedCatalog()
	if c == nil || key == "" {
		return false
	}
	_, ok := c.Provider(key)
	return ok
}

// LookupProviderOffer reports whether provider serves id as an offer in
// modelwire's embedded catalog.
func LookupProviderOffer(provider, id string) bool {
	c := embeddedCatalog()
	if c == nil || provider == "" || id == "" {
		return false
	}
	p, ok := c.Provider(provider)
	if !ok {
		return false
	}
	_, ok = p.Offer(id)
	return ok
}

// NormalizeProviderKey maps common upstream provider aliases to modelwire's
// canonical catalog provider keys.
func NormalizeProviderKey(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch s {
	case "x-ai", "x.ai":
		return "xai"
	case "z-ai", "zai":
		return "zhipu"
	case "moonshotai":
		return "moonshot"
	case "google-vertex", "vertex":
		return "google"
	case "dashscope", "qwen":
		return "alibaba"
	case "volcengine", "ark":
		return "bytedance"
	case "meta-llama":
		return "meta"
	case "mistralai":
		return "mistral"
	default:
		return s
	}
}

// StripEffortSuffix removes a trailing thinking/effort qualifier from a model
// option id, such as "-high", "-xhigh", "-extra-high", or " (High)".
func StripEffortSuffix(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false
	}
	if i := strings.LastIndexByte(s, '('); i > 0 && strings.HasSuffix(s, ")") {
		inner := strings.ToLower(strings.TrimSpace(s[i+1 : len(s)-1]))
		if isEffortWord(inner) {
			return strings.TrimSpace(s[:i]), true
		}
	}
	lower := strings.ToLower(s)
	for _, suffix := range []string{"-extra-high", "-xhigh", "-high", "-medium", "-low", "-minimal"} {
		if strings.HasSuffix(lower, suffix) && len(s) > len(suffix) {
			return s[:len(s)-len(suffix)], true
		}
	}
	return s, false
}

func isEffortWord(s string) bool {
	switch s {
	case "minimal", "low", "medium", "high", "xhigh", "extra high", "extra-high":
		return true
	default:
		return false
	}
}

// dottedToDashedVersion converts Claude-style dotted version numbers
// (e.g. "claude-opus-4.6") to catalog hyphen form ("claude-opus-4-6").
func dottedToDashedVersion(s string) string {
	if !strings.HasPrefix(s, "claude-") || !strings.Contains(s, ".") {
		return ""
	}
	return strings.ReplaceAll(s, ".", "-")
}
