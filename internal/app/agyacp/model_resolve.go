package agyacp

import (
	"strings"

	"github.com/openvandra/vandra/internal/app/acpagent"
)

// antigravityAliases map Antigravity's documented Orchestrator / Worker role
// ids and display-style model names to their canonical modelwire catalog ids.
var antigravityAliases = map[string]string{
	"gemini-pro-orchestrator":        "gemini-4-carbon",
	"gemini-pro-orchestrator-carbon": "gemini-4-carbon",
	"gemini-pro-orchestrator-argon":  "gemini-4-argon",
	"gemini-pro-orchestrator-g1-pro": "gemini-4-argon",
	"gemini-pro-orchestrator-neon":   "gemini-4-neon",
	"gemini-flash-worker-agy":        "gemini-4-hydrogen",
	"orchestrator (carbon)":          "gemini-4-carbon",
	"orchestrator (argon)":           "gemini-4-argon",
	"orchestrator (neon)":            "gemini-4-neon",
	"gemini carbon":                  "gemini-4-carbon",
	"gemini argon":                   "gemini-4-argon",
	"gemini neon":                    "gemini-4-neon",
	"gemini hydrogen":                "gemini-4-hydrogen",
}

// ResolveModel maps an Antigravity ACP model option value to its canonical
// modelwire catalog (provider, model) pair, returning ("", raw) unchanged
// when raw is not recognized.
func ResolveModel(raw string) (provider, model string) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", ""
	}
	if p, m, ok := acpagent.LookupCatalogModel(s); ok {
		return p, m
	}
	trimmed := stripAgyPrefix(s)
	if trimmed != s {
		if p, m, ok := acpagent.LookupCatalogModel(trimmed); ok {
			return p, m
		}
	}
	if canonical, ok := lookupAgyAlias(trimmed); ok {
		if p, m, found := acpagent.LookupCatalogModel(canonical); found {
			return p, m
		}
		return "google", canonical
	}
	if base, stripped := acpagent.StripEffortSuffix(trimmed); stripped {
		if p, m, ok := acpagent.LookupCatalogModel(base); ok {
			return p, m
		}
		if canonical, ok := lookupAgyAlias(base); ok {
			if p, m, found := acpagent.LookupCatalogModel(canonical); found {
				return p, m
			}
			return "google", canonical
		}
	}
	return "", s
}

func stripAgyPrefix(s string) string {
	lower := strings.ToLower(s)
	for _, pre := range []string{"agy-cli/", "antigravity/", "google/", "anthropic/"} {
		if strings.HasPrefix(lower, pre) {
			return s[len(pre):]
		}
	}
	return s
}

func lookupAgyAlias(s string) (string, bool) {
	lower := strings.ToLower(strings.TrimSpace(s))
	if canonical, ok := antigravityAliases[lower]; ok {
		return canonical, true
	}
	return "", false
}
