package app

import (
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"unicode"

	"github.com/Bowl42/modelwire/catalog"
	catalogdata "github.com/Bowl42/modelwire/catalog/embedded"
	"github.com/Bowl42/modelwire/dialect"
	"github.com/Bowl42/modelwire/upstream"
	"github.com/openvandra/vandra/internal/apppb"

	// The dialects agents reach providers through, and those that list
	// their models: a dialect resolves only with its codec registered.
	_ "github.com/Bowl42/modelwire/dialect/anthropic"
	_ "github.com/Bowl42/modelwire/dialect/anthropic/models"
	_ "github.com/Bowl42/modelwire/dialect/google/generatecontent"
	_ "github.com/Bowl42/modelwire/dialect/google/models"
	_ "github.com/Bowl42/modelwire/dialect/openai/chat"
	_ "github.com/Bowl42/modelwire/dialect/openai/models"
	_ "github.com/Bowl42/modelwire/dialect/openai/responses"
	_ "github.com/Bowl42/modelwire/dialect/openrouter/models"
)

const (
	maxDialects      = 8
	maxTargetKey     = 64
	maxTargetEntries = 8
	maxVariable      = 256
	maxProblems      = 16
)

// modelCatalog is the model catalog Vandra is built with, loaded once.
var modelCatalog = sync.OnceValues(catalogdata.Catalog)

// knownDialect tells whether name is a chat dialect of the catalog that
// a provider can be reached through here.
func knownDialect(name string) bool {
	if catalog.Vocabulary().Kind(name) != "chat" {
		return false
	}
	_, err := dialect.Lookup[*dialect.Chat](name)
	return err == nil
}

// providerDialects checks the dialects a provider is to be used through.
func providerDialects(in []string) ([]string, error) {
	var out []string
	for _, d := range in {
		if !knownDialect(d) {
			return nil, invalid("unknown dialect " + quoted(d))
		}
		if !slices.Contains(out, d) {
			out = append(out, d)
		}
	}
	if len(out) == 0 || len(out) > maxDialects {
		return nil, invalid("an endpoint is used through one to eight dialects")
	}
	return out, nil
}

// checkTarget checks what a target holds before it is resolved, and
// gives it back normalised.
func checkTarget(t *apppb.ProviderTarget) (*apppb.ProviderTarget, error) {
	switch x := t.GetTarget().(type) {
	case *apppb.ProviderTarget_Catalog:
		c := x.Catalog
		for _, s := range []string{c.GetProvider(), c.GetSite(), c.GetRegion()} {
			if !targetKey(s) {
				return nil, invalid("a catalog target names its provider, site and region by key")
			}
		}
		if c.GetProvider() == "" {
			return nil, invalid("a catalog target names its provider")
		}
		if len(c.GetEndpoints()) > maxTargetEntries || len(c.GetVariables()) > maxTargetEntries {
			return nil, invalid("a catalog target names at most eight endpoints and variables")
		}
		for d, e := range c.GetEndpoints() {
			if !knownDialect(d) || e == "" || !targetKey(e) {
				return nil, invalid("an endpoint is named by key, for a known dialect")
			}
		}
		for k, v := range c.GetVariables() {
			if k == "" || !targetKey(k) || len(v) > maxVariable || strings.ContainsFunc(v, unicode.IsControl) {
				return nil, invalid("a variable is a key and one line of at most 256 bytes")
			}
		}
		return &apppb.ProviderTarget{Target: &apppb.ProviderTarget_Catalog{Catalog: &apppb.CatalogTarget{
			Provider: c.GetProvider(), Site: c.GetSite(), Region: c.GetRegion(),
			Endpoints: nonEmpty(c.GetEndpoints()), Variables: nonEmpty(c.GetVariables())}}}, nil
	case *apppb.ProviderTarget_Manual:
		m := x.Manual
		raw, err := manualBase(m.GetBaseUrl(), m.GetMode())
		if err != nil {
			return nil, err
		}
		if raw == "" {
			return nil, invalid("a relay needs its base URL")
		}
		if len(m.GetBases()) > maxDialects {
			return nil, invalid("a relay names at most eight bases of its own")
		}
		var bases map[string]*apppb.DialectBase
		for d, b := range m.GetBases() {
			if !knownDialect(d) {
				return nil, invalid("a base is named for a known dialect")
			}
			url, err := manualBase(b.GetBaseUrl(), b.GetMode())
			if err != nil {
				return nil, err
			}
			if bases == nil {
				bases = map[string]*apppb.DialectBase{}
			}
			bases[d] = &apppb.DialectBase{BaseUrl: url, Mode: b.GetMode()}
		}
		ref, err := checkReference(m.GetPriceReference())
		if err != nil {
			return nil, err
		}
		return &apppb.ProviderTarget{Target: &apppb.ProviderTarget_Manual{Manual: &apppb.ManualTarget{BaseUrl: raw, Mode: m.GetMode(), Bases: bases, PriceReference: ref}}}, nil
	}
	return nil, invalid("an endpoint needs a catalog or a manual target")
}

// checkReference checks a price reference, given back normalised: nil
// for one that names nothing.
func checkReference(r *apppb.PriceReference) (*apppb.PriceReference, error) {
	switch {
	case r.GetPublisher():
		return &apppb.PriceReference{By: &apppb.PriceReference_Publisher{Publisher: true}}, nil
	case r.GetCatalog() == "":
		return nil, nil
	}
	id := r.GetCatalog()
	if !targetKey(id) {
		return nil, invalid("a price reference names a catalog provider by key")
	}
	cat, err := modelCatalog()
	if err != nil {
		return nil, err
	}
	if _, ok := cat.Provider(id); !ok {
		return nil, invalid("a price reference names a provider of the catalog")
	}
	return &apppb.PriceReference{By: &apppb.PriceReference_Catalog{Catalog: id}}, nil
}

// manualBase checks a relay's base URL as typed, which modelwire reads,
// and how it is to be read.
func manualBase(raw string, mode apppb.BaseMode) (string, error) {
	raw = strings.TrimSpace(raw)
	if len(raw) > maxBaseURL || strings.ContainsFunc(raw, unicode.IsControl) {
		return "", invalid("a base URL is one line of at most 512 bytes")
	}
	if _, ok := baseModes[mode]; !ok {
		return "", invalid("unknown base URL mode")
	}
	return raw, nil
}

func targetKey(s string) bool {
	return len(s) <= maxTargetKey && !strings.ContainsFunc(s, func(r rune) bool {
		return r >= 0x80 || !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("._-", r)
	})
}

func nonEmpty(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	return maps.Clone(m)
}

var baseModes = map[apppb.BaseMode]upstream.BaseMode{
	apppb.BaseMode_BASE_MODE_CHECKED:   upstream.BaseChecked,
	apppb.BaseMode_BASE_MODE_CORRECTED: upstream.BaseCorrected,
	apppb.BaseMode_BASE_MODE_EXACT:     upstream.BaseExact,
	apppb.BaseMode_BASE_MODE_ROOT:      upstream.BaseRoot,
}

// upstreamTarget is t as modelwire describes it, used through dialects.
// A relay is reached with its dialects' native auth, and its models
// listed as relays list them.
func upstreamTarget(t *apppb.ProviderTarget, dialects []string) upstream.Target {
	if m := t.GetManual(); m != nil {
		var bases map[string]upstream.DialectBase
		for d, b := range m.GetBases() {
			// A base kept for a dialect not used now stays for when it is.
			if slices.Contains(dialects, d) {
				if bases == nil {
					bases = map[string]upstream.DialectBase{}
				}
				bases[d] = upstream.DialectBase{URL: b.GetBaseUrl(), Mode: baseModes[b.GetMode()]}
			}
		}
		return upstream.ManualTarget{BaseURL: m.GetBaseUrl(), Mode: baseModes[m.GetMode()], Bases: bases, Dialects: dialects,
			Preset: upstream.NativeAuth, RelayConventions: true}
	}
	c := t.GetCatalog()
	return upstream.CatalogTarget{Provider: c.GetProvider(), Site: c.GetSite(), Region: c.GetRegion(),
		Endpoints: c.GetEndpoints(), Variables: c.GetVariables(), Dialects: dialects}
}

// resolveTarget resolves a checked target for dialects against the
// catalog: an *upstream.Error per problem, joined, where it does not.
func resolveTarget(t *apppb.ProviderTarget, dialects []string) (*upstream.Upstream, error) {
	cat, err := modelCatalog()
	if err != nil {
		return nil, err
	}
	return upstream.Resolve(cat, upstreamTarget(t, dialects))
}

// targetRejection is why a target does not resolve, in words.
func targetRejection(err error) error {
	var words []string
	for _, p := range problemsOf(err) {
		words = append(words, p.GetMessage())
	}
	return invalid(strings.Join(words, "; "))
}

var problemCodes = []struct {
	err  error
	code string
}{
	{upstream.ErrAmbiguousTarget, "ambiguous_target"},
	{upstream.ErrMissingVariable, "missing_variable"},
	{upstream.ErrOfficialEndpoint, "official_endpoint"},
	{upstream.ErrAmbiguousBase, "ambiguous_base"},
	{upstream.ErrRegionNotServed, "region_not_served"},
	{upstream.ErrDialectNotServed, "dialect_not_served"},
	{upstream.ErrUnknownDialect, "unknown_dialect"},
	{upstream.ErrInvalidTarget, "invalid_target"},
	{upstream.ErrInvalidBase, "invalid_base"},
	{upstream.ErrDoubledSegment, "invalid_base"},
}

// problemsOf lists what err says is wrong with a target, each problem
// modelwire found as one.
func problemsOf(err error) []*apppb.ProviderProblem {
	var errs []error
	if j, ok := err.(interface{ Unwrap() []error }); ok {
		errs = j.Unwrap()
	} else if err != nil {
		errs = []error{err}
	}
	var out []*apppb.ProviderProblem
	for _, e := range errs[:min(len(errs), maxProblems)] {
		var ue *upstream.Error
		if !errors.As(e, &ue) {
			out = append(out, &apppb.ProviderProblem{Code: "other", Message: truncate(e.Error(), maxModelText)})
			continue
		}
		p := &apppb.ProviderProblem{Code: "other", Reason: string(ue.Reason), Dialect: ue.Dialect, Endpoint: ue.Endpoint,
			Name: ue.Name, Candidates: ue.Candidates, Message: truncate(strings.TrimPrefix(ue.Error(), "upstream: "), 1024)}
		for _, c := range problemCodes {
			if errors.Is(ue, c.err) {
				p.Code = c.code
				break
			}
		}
		for _, m := range ue.Matches {
			p.Matches = append(p.Matches, catalogTargetOf(m.Target))
		}
		out = append(out, p)
	}
	return out
}

func catalogTargetOf(t upstream.CatalogTarget) *apppb.CatalogTarget {
	return &apppb.CatalogTarget{Provider: t.Provider, Site: t.Site, Region: t.Region,
		Endpoints: nonEmpty(t.Endpoints), Variables: nonEmpty(t.Variables)}
}

func quoted(s string) string { return `"` + truncate(s, maxTargetKey) + `"` }
