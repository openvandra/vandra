package app

import (
	"regexp"
	"slices"
	"strings"

	"github.com/openvandra/vandra/internal/apppb"
)

const (
	maxProviderPatterns   = 32
	maxProviderPatternLen = 128
)

var freeModelWordRe = regexp.MustCompile(`(?i)(^|[^a-z])free($|[^a-z])`)

// isFreeModelID reports whether id names a free model (e.g. ":free", "-free"),
// matching "free" as a word rather than a substring like "freedom-7b".
func isFreeModelID(id string) bool {
	return freeModelWordRe.MatchString(id)
}

func validModelMode(m apppb.ProviderModelMode) bool {
	switch m {
	case apppb.ProviderModelMode_PROVIDER_MODEL_MODE_UNSPECIFIED,
		apppb.ProviderModelMode_PROVIDER_MODEL_MODE_ALL,
		apppb.ProviderModelMode_PROVIDER_MODEL_MODE_PICKED,
		apppb.ProviderModelMode_PROVIDER_MODEL_MODE_FREE,
		apppb.ProviderModelMode_PROVIDER_MODEL_MODE_NONE:
		return true
	default:
		return false
	}
}

// isRestrictedModelMode reports whether mode intentionally narrows a
// provider's offered models so an empty result must not fall back to the
// agent's own catalog.
func isRestrictedModelMode(m apppb.ProviderModelMode) bool {
	switch m {
	case apppb.ProviderModelMode_PROVIDER_MODEL_MODE_NONE,
		apppb.ProviderModelMode_PROVIDER_MODEL_MODE_FREE,
		apppb.ProviderModelMode_PROVIDER_MODEL_MODE_PICKED:
		return true
	default:
		return false
	}
}

// isFreeModel reports whether id is free on provider p: authoritative observed
// or catalogued pricing takes precedence over the id word heuristic.
func isFreeModel(p *apppb.Provider, id string) bool {
	if meta := p.GetModelMeta()[id]; meta != nil && (meta.GetFree() || meta.GetPrice() != "") {
		return meta.GetFree()
	}
	return isFreeModelID(id)
}

type compiledModelPattern struct {
	freeOnly bool
	re       *regexp.Regexp
}

func compileModelPattern(raw string) (compiledModelPattern, error) {
	s := strings.TrimSpace(raw)
	if s == "" || len(s) > maxProviderPatternLen || !printable(s) {
		return compiledModelPattern{}, invalid("invalid model pattern")
	}
	var freeOnly bool
	if strings.HasPrefix(strings.ToLower(s), "free:") {
		freeOnly = true
		s = strings.TrimSpace(s[5:])
		if s == "" {
			return compiledModelPattern{}, invalid("invalid model pattern")
		}
	}
	var expr string
	if strings.HasPrefix(strings.ToLower(s), "re:") {
		body := strings.TrimSpace(s[3:])
		if body == "" {
			return compiledModelPattern{}, invalid("empty regex model pattern")
		}
		expr = "(?i)" + body
	} else {
		// Glob pattern: case-insensitive '*' wildcard over the full model id.
		var b strings.Builder
		b.WriteString("(?i)^")
		for i, part := range strings.Split(s, "*") {
			if i > 0 {
				b.WriteString(".*")
			}
			b.WriteString(regexp.QuoteMeta(part))
		}
		b.WriteString("$")
		expr = b.String()
	}
	re, err := regexp.Compile(expr)
	if err != nil {
		return compiledModelPattern{}, invalid("invalid regex model pattern: " + raw)
	}
	return compiledModelPattern{freeOnly: freeOnly, re: re}, nil
}

func (c compiledModelPattern) matches(id string, free bool) bool {
	if c.freeOnly && !free {
		return false
	}
	return c.re.MatchString(id)
}

func cleanModelPatterns(in []string) ([]string, error) {
	if len(in) > maxProviderPatterns {
		return nil, invalid("at most 32 model patterns per provider")
	}
	var out []string
	for _, raw := range in {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		if _, err := compileModelPattern(s); err != nil {
			return nil, err
		}
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out, nil
}

// modelsFor resolves the model ids p exposes through dialect d according to
// its ModelMode, explicit picks, patterns, and upstream listed models.
func modelsFor(p *apppb.Provider, d string) []string {
	listed := p.GetListed()[d].GetIds()
	switch p.GetModelMode() {
	case apppb.ProviderModelMode_PROVIDER_MODEL_MODE_NONE:
		return nil
	case apppb.ProviderModelMode_PROVIDER_MODEL_MODE_FREE:
		var out []string
		for _, id := range listed {
			if isFreeModel(p, id) {
				out = append(out, id)
			}
		}
		return out
	case apppb.ProviderModelMode_PROVIDER_MODEL_MODE_PICKED:
		chosen := p.GetModels()[d].GetIds()
		patterns := p.GetModelPatterns()
		if len(patterns) == 0 {
			return chosen
		}
		compiled := make([]compiledModelPattern, 0, len(patterns))
		for _, raw := range patterns {
			if c, err := compileModelPattern(raw); err == nil {
				compiled = append(compiled, c)
			}
		}
		out := slices.Clone(chosen)
		for _, id := range listed {
			if slices.Contains(out, id) {
				continue
			}
			free := isFreeModel(p, id)
			for _, c := range compiled {
				if c.matches(id, free) {
					out = append(out, id)
					break
				}
			}
		}
		return out
	default:
		return listed
	}
}
