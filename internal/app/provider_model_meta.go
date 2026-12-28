package app

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/Bowl42/modelwire/catalog"
	"github.com/Bowl42/modelwire/neutral"
	"github.com/openvandra/vandra/internal/app/internal/prices"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// normalizePublisherKey maps upstream owned_by / catalog publisher keys to
// canonical maker identifiers used across backend and web grouping.
func normalizePublisherKey(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	switch {
	case s == "anthropic" || strings.Contains(s, "anthropic"):
		return "anthropic"
	case s == "openai" || s == "system" || strings.Contains(s, "openai"):
		return "openai"
	case s == "google" || s == "vertex" || strings.Contains(s, "google"):
		return "google"
	case s == "deepseek" || strings.Contains(s, "deepseek"):
		return "deepseek"
	case s == "xai" || s == "x-ai" || s == "x.ai":
		return "xai"
	case s == "alibaba" || s == "qwen" || strings.Contains(s, "alibaba") || strings.Contains(s, "dashscope"):
		return "qwen"
	case s == "moonshot" || strings.Contains(s, "moonshot"):
		return "moonshot"
	case s == "zhipu" || s == "z-ai" || s == "zai" || strings.Contains(s, "zhipu"):
		return "zhipu"
	case s == "minimax" || strings.Contains(s, "minimax"):
		return "minimax"
	case s == "mistral" || s == "mistralai" || strings.Contains(s, "mistral"):
		return "mistral"
	case s == "xiaomi" || strings.Contains(s, "xiaomi"):
		return "xiaomi"
	case s == "meta" || s == "meta-llama":
		return "meta"
	case s == "amazon" || s == "bedrock":
		return "amazon"
	case s == "bytedance" || s == "volcengine" || s == "ark":
		return "bytedance"
	case s == "nvidia":
		return "nvidia"
	default:
		return ""
	}
}

func formatUSDAmount(perMillion float64) string {
	switch {
	case perMillion == 0:
		return "$0"
	case perMillion >= 10:
		return "$" + trimTrailingZeros(fmt.Sprintf("%.2f", perMillion))
	case perMillion >= 0.1:
		return "$" + trimTrailingZeros(fmt.Sprintf("%.2f", perMillion))
	default:
		return "$" + trimTrailingZeros(fmt.Sprintf("%.3f", perMillion))
	}
}

func trimTrailingZeros(s string) string {
	if !strings.Contains(s, ".") {
		return s
	}
	s = strings.TrimRight(s, "0")
	return strings.TrimRight(s, ".")
}

func formatPerMillionPrice(inPerM, outPerM float64) string {
	return formatUSDAmount(inPerM) + " / " + formatUSDAmount(outPerM)
}

func parseCatalogInstantMs(raw string) int64 {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04Z07:00", "2006-01-02", "2006-01"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UnixMilli()
		}
	}
	return 0
}

func parseNonNegativeDecimal(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0, false
	}
	return v, true
}

func catalogModelFor(cat *catalog.Catalog, providerKey, id string) *catalog.Model {
	if cat == nil {
		return nil
	}
	if providerKey != "" {
		if prov, ok := cat.Provider(providerKey); ok {
			if offer, ok := prov.Offer(id); ok {
				if m, err := offer.Model(); err == nil {
					return m
				}
			}
		}
	}
	candidates := []string{id}
	if slash := strings.IndexByte(id, '/'); slash >= 0 && slash+1 < len(id) {
		candidates = append(candidates, id[slash+1:])
	}
	for _, cand := range candidates {
		if m, ok := cat.Model(cand); ok {
			return m
		}
		if m, _, ok := cat.Legacy(cand); ok {
			return m
		}
	}
	return nil
}

// buildModelMeta merges live modelwire ModelInfo observations with the
// embedded modelwire catalog and prices table for a set of model ids.
func buildModelMeta(
	ids []string,
	prev map[string]*apppb.ProviderModelMeta,
	observed map[string]neutral.ModelInfo,
	catalogProvider string,
	cat *catalog.Catalog,
	pr *prices.Prices,
) map[string]*apppb.ProviderModelMeta {
	if len(ids) == 0 {
		return nil
	}
	now := time.Now()
	out := map[string]*apppb.ProviderModelMeta{}
	for _, id := range ids {
		if _, done := out[id]; done {
			continue
		}
		var meta *apppb.ProviderModelMeta
		if p := prev[id]; p != nil {
			meta = proto.CloneOf(p)
		} else {
			meta = &apppb.ProviderModelMeta{}
		}
		hasAuthoritativePrice := false

		// 1. Live upstream ModelInfo from modelwire dialect/*/models.
		if info, ok := observed[id]; ok {
			if name := strings.TrimSpace(info.DisplayName); name != "" {
				meta.DisplayName = truncate(name, maxModelText)
			}
			if pub := normalizePublisherKey(info.OwnedBy); pub != "" {
				meta.Publisher = pub
			}
			if info.Created > 0 {
				meta.CreatedMs = info.Created * 1000
			}
			if info.ContextWindow != nil && *info.ContextWindow > 0 {
				meta.ContextWindow = int64(*info.ContextWindow)
			} else if info.InputTokenLimit != nil && *info.InputTokenLimit > 0 && meta.ContextWindow == 0 {
				meta.ContextWindow = int64(*info.InputTokenLimit)
			}
			if info.Thinking != nil {
				meta.Thinking = *info.Thinking
			}
			if info.Lifecycle == "deprecated" || info.Lifecycle == "retired" || info.DeprecatedAt != "" || info.RetiresAt != "" {
				meta.Deprecated = true
			}
			if len(info.Prices) > 0 {
				inTok, okIn := parseNonNegativeDecimal(info.Prices["text_in"])
				outTok, okOut := parseNonNegativeDecimal(info.Prices["text_out"])
				if okIn && okOut {
					hasAuthoritativePrice = true
					meta.ObservedPrice = true
					if inTok == 0 && outTok == 0 {
						meta.Free = true
						meta.Price = "Free"
					} else {
						meta.Free = false
						meta.Price = formatPerMillionPrice(inTok*1_000_000, outTok*1_000_000)
					}
				}
			}
			if !hasAuthoritativePrice {
				// Live listing did not state a price for this model; clear any
				// prior price so catalog/price-table lookup recomputes cleanly.
				meta.ObservedPrice = false
				meta.Free = false
				meta.Price = ""
			}
		} else if meta.GetObservedPrice() {
			// Price-table refresh without a new live observation preserves the
			// endpoint's previously observed pricing.
			hasAuthoritativePrice = true
		} else {
			// Derived pricing (catalog or id heuristic) is recomputed from the
			// current price table on every refresh.
			meta.Free = false
			meta.Price = ""
		}

		// 2. Embedded modelwire catalog facts.
		if cm := catalogModelFor(cat, catalogProvider, id); cm != nil {
			if meta.DisplayName == "" && cm.DisplayName != "" {
				meta.DisplayName = truncate(cm.DisplayName, maxModelText)
			}
			if meta.Publisher == "" && cm.Publisher != nil {
				meta.Publisher = normalizePublisherKey(cm.Publisher.Key)
			}
			if meta.CreatedMs == 0 {
				meta.CreatedMs = parseCatalogInstantMs(cm.ReleasedAt)
			}
			if meta.ContextWindow == 0 && cm.Text != nil && cm.Text.ContextWindow != nil && *cm.Text.ContextWindow > 0 {
				meta.ContextWindow = int64(*cm.Text.ContextWindow)
			}
			if !meta.Thinking && cm.Thinking != nil {
				meta.Thinking = true
			}
			if cm.Lifecycle == "deprecated" || cm.Lifecycle == "retired" {
				meta.Deprecated = true
			}
		}

		// 3. Pricing & context window fallback via prices.Prices (catalog + models.dev).
		if pr != nil {
			if pm, ok := pr.Lookup(catalogProvider, id); ok {
				if meta.ContextWindow == 0 && pm.Window > 0 {
					meta.ContextWindow = pm.Window
				}
				if !hasAuthoritativePrice && meta.Price == "" {
					inCost, okIn := pm.Cost(prices.Tokens{Input: 1_000_000}, now)
					outCost, okOut := pm.Cost(prices.Tokens{Output: 1_000_000}, now)
					if okIn && okOut {
						hasAuthoritativePrice = true
						if inCost.USD == 0 && outCost.USD == 0 {
							meta.Free = true
							meta.Price = "Free"
						} else {
							meta.Free = false
							meta.Price = formatPerMillionPrice(inCost.USD, outCost.USD)
						}
					}
				}
			}
		}

		// 4. Heuristic free fallback only when no price was stated.
		if !hasAuthoritativePrice && meta.Price == "" && isFreeModelID(id) {
			meta.Free = true
			meta.Price = "Free"
		}

		if meta.DisplayName != "" || meta.Publisher != "" || meta.CreatedMs != 0 ||
			meta.ContextWindow != 0 || meta.Thinking || meta.Free || meta.Deprecated || meta.Price != "" {
			out[id] = meta
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
