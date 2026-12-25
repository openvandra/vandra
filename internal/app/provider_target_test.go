package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func resolved(t *testing.T, target *apppb.ProviderTarget, dialects ...string) *apppb.ProviderResolution {
	t.Helper()
	b, err := providerResolver{}.Query(context.Background(), keywire.Peer{Role: keywire.RoleOwner}, mustMarshal(&apppb.ResolveProvider{Target: target, Dialects: dialects}))
	if err != nil {
		t.Fatal(err)
	}
	out := &apppb.ProviderResolution{}
	if err := proto.Unmarshal(b, out); err != nil {
		t.Fatal(err)
	}
	return out
}

// A target that names too little, or a catalogued host typed as a relay,
// is refused up front, saying what would do, rather than failing turns.
func TestTargetsAreResolvedUpFront(t *testing.T) {
	const chat = "openai.chat_completions"
	for name, c := range map[string]struct {
		target   *apppb.ProviderTarget
		dialects []string
		code     string
		want     func(*apppb.ProviderProblem) bool
	}{
		"which site": {catalogTarget(&apppb.CatalogTarget{Provider: "zhipu"}), []string{dMessages}, "ambiguous_target",
			func(p *apppb.ProviderProblem) bool {
				return p.GetReason() == "site_choice" && slices.Equal(p.GetCandidates(), []string{"cn", "intl"})
			}},
		"which plan": {catalogTarget(&apppb.CatalogTarget{Provider: "zhipu", Site: "cn"}), []string{chat}, "ambiguous_target",
			func(p *apppb.ProviderProblem) bool {
				return p.GetReason() == "endpoint_choice" && p.GetDialect() == chat && slices.Contains(p.GetCandidates(), "coding")
			}},
		"which workspace": {catalogTarget(&apppb.CatalogTarget{Provider: "alibaba", Site: "intl", Region: "ap-southeast-1",
			Endpoints: map[string]string{dMessages: "workspace_anthropic_ap-southeast-1"}}), []string{dMessages}, "missing_variable",
			func(p *apppb.ProviderProblem) bool { return p.GetName() == "workspace_id" }},
		"official host": {manualTarget("https://api.deepseek.com/anthropic", apppb.BaseMode_BASE_MODE_EXACT), []string{dMessages}, "official_endpoint",
			func(p *apppb.ProviderProblem) bool {
				return len(p.GetMatches()) > 0 && p.GetMatches()[0].GetProvider() == "deepseek" && p.GetMatches()[0].GetEndpoints()[dMessages] == "anthropic"
			}},
		"no version": {manualTarget("https://relay.example", apppb.BaseMode_BASE_MODE_CHECKED), []string{dResponses}, "ambiguous_base",
			func(p *apppb.ProviderProblem) bool { return p.GetReason() == "version_missing" }},
	} {
		got := resolved(t, c.target, c.dialects...)
		if len(got.GetDialects()) != 0 || len(got.GetProblems()) == 0 {
			t.Errorf("%s: resolved %v", name, got)
			continue
		}
		p := got.GetProblems()[0]
		if p.GetCode() != c.code || !c.want(p) || p.GetMessage() == "" {
			t.Errorf("%s: problem %v", name, p)
		}
	}
	// Once named, the same resolves, each dialect where it goes.
	got := resolved(t, catalogTarget(&apppb.CatalogTarget{Provider: "zhipu", Site: "cn", Endpoints: map[string]string{chat: "coding"}}), chat, dMessages)
	if len(got.GetProblems()) != 0 || len(got.GetDialects()) != 2 || got.GetDialects()[0].GetBaseUrl() != "https://open.bigmodel.cn/api/coding/paas/v4" {
		t.Fatalf("resolved %v", got)
	}
	got = resolved(t, manualTarget("https://relay.example", apppb.BaseMode_BASE_MODE_ROOT), dResponses)
	if len(got.GetDialects()) != 1 || got.GetDialects()[0].GetBaseUrl() != "https://relay.example/v1" || len(got.GetDialects()[0].GetChanges()) != 1 {
		t.Fatalf("a relay's root resolved %v", got)
	}
	// A dialect served on another host has its own base.
	split := manualTarget("https://relay.example", apppb.BaseMode_BASE_MODE_CHECKED)
	split.GetManual().Bases = map[string]*apppb.DialectBase{dResponses: {BaseUrl: "https://other.example/v1", Mode: apppb.BaseMode_BASE_MODE_CHECKED}}
	got = resolved(t, split, dMessages, dResponses)
	if len(got.GetDialects()) != 2 || got.GetDialects()[0].GetBaseUrl() != "https://relay.example" || got.GetDialects()[1].GetBaseUrl() != "https://other.example/v1" {
		t.Fatalf("a relay split across hosts resolved %v", got)
	}
}

func TestSavingRefusesATargetThatDoesNotResolve(t *testing.T) {
	f := newProvidedFixture(t)
	m := endpoint()
	m.Target = catalogTarget(&apppb.CatalogTarget{Provider: "zhipu"})
	err := f.do("provider.save", m)
	if r := (*state.Rejection)(nil); !errors.As(err, &r) || r.Code != "invalid" || !strings.Contains(r.Message, "cn, intl") {
		t.Fatalf("saved, or refused as %v", err)
	}
	if len(f.rows(providers)) != 0 {
		t.Fatal("saved")
	}
}

// The catalog offers the providers that serve a dialect agents speak with
// a key, and only their endpoints that do.
func TestTheCatalogOffersWhatAgentsCanUse(t *testing.T) {
	f := newProvidedFixture(t)
	b, err := providerCatalogLister{f.app}.Query(f.ctx, keywire.Peer{Role: keywire.RoleOwner}, mustMarshal(&apppb.ListProviderCatalog{Dialects: []string{"no.such"}}))
	if err != nil {
		t.Fatal(err)
	}
	got := &apppb.ProviderCatalog{}
	if err := proto.Unmarshal(b, got); err != nil {
		t.Fatal(err)
	}
	ids := map[string]*apppb.CatalogProvider{}
	for _, p := range got.GetProviders() {
		ids[p.GetId()] = p
		for _, s := range p.GetSites() {
			for _, e := range s.GetEndpoints() {
				if !slices.Equal(e.GetDialects(), []string{dResponses}) {
					t.Fatalf("%s %s %s offers %v", p.GetId(), s.GetKey(), e.GetKey(), e.GetDialects())
				}
			}
		}
	}
	if ids["openai"] == nil || ids["anthropic"] != nil {
		t.Fatalf("offered %v", got)
	}
}

// BenchmarkResolveTarget is what each turn through an endpoint spends
// resolving its target.
func BenchmarkResolveTarget(b *testing.B) {
	t := catalogTarget(&apppb.CatalogTarget{Provider: "zhipu", Site: "cn", Endpoints: map[string]string{"openai.chat_completions": "coding"}})
	if _, err := resolveTarget(t, []string{dMessages}); err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		if _, err := resolveTarget(t, []string{dMessages}); err != nil {
			b.Fatal(err)
		}
	}
}

// A relay serving dialects of several versions at its root resolves in
// no single reading as typed: the Node says which reading would do,
// rather than leaving the form refused.
func TestAManualTargetThatDoesNotResolveSaysWhichModeWould(t *testing.T) {
	both := []string{dMessages, dResponses}
	for base, want := range map[string]apppb.BaseMode{
		"http://127.0.0.1:3425":    apppb.BaseMode_BASE_MODE_ROOT,
		"http://127.0.0.1:3425/v1": apppb.BaseMode_BASE_MODE_CORRECTED,
		// An official host is to be set up from the catalog, in any mode.
		"https://api.deepseek.com/anthropic": apppb.BaseMode_BASE_MODE_UNSPECIFIED,
	} {
		got := resolved(t, manualTarget(base, apppb.BaseMode_BASE_MODE_CHECKED), both...)
		if len(got.GetProblems()) == 0 || got.GetMode() != want {
			t.Errorf("%s: mode %v, problems %v", base, got.GetMode(), got.GetProblems())
		}
	}
	if got := resolved(t, manualTarget("http://127.0.0.1:3425", apppb.BaseMode_BASE_MODE_ROOT), both...); got.GetMode() != apppb.BaseMode_BASE_MODE_UNSPECIFIED {
		t.Fatalf("a resolving target offered mode %v", got.GetMode())
	}
}
