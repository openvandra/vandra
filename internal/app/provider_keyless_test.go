package app

import (
	"errors"
	"testing"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

func TestKeylessModelListingIsExplicitAndDoesNotUseASavedKey(t *testing.T) {
	f := newProvidedFixture(t)
	srv, _ := modelsServer(t, secret)
	saved := endpoint()
	saved.Target = rootOf(srv, "")
	f.must("provider.save", saved)
	got, err := f.listModels(&apppb.ListProviderModels{Id: pid, Target: saved.Target, Dialects: []string{dResponses}, NoKey: true})
	if err != nil || got.GetErrors()[dResponses] != "HTTP 401" || len(got.GetListed()) != 0 {
		t.Fatalf("keyless listing used the saved key: %v, %v", got, err)
	}
	for name, ask := range map[string]*apppb.ListProviderModels{
		"catalog":  {Target: catalogTarget(&apppb.CatalogTarget{Provider: "openai"}), Dialects: []string{dResponses}, NoKey: true},
		"secret":   {Target: saved.Target, Dialects: []string{dResponses}, Secret: secret, NoKey: true},
		"implicit": {Target: saved.Target, Dialects: []string{dResponses}},
	} {
		_, err := f.listModels(ask)
		var rejection *state.Rejection
		if !errors.As(err, &rejection) || rejection.Code != "invalid" {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestKeylessModelListingUsesTheAgentsPlaceholder(t *testing.T) {
	f := newProvidedFixture(t)
	srv, _ := modelsServer(t, noKeySecret)
	got, err := f.listModels(&apppb.ListProviderModels{Target: rootOf(srv, ""), Dialects: []string{dResponses}, NoKey: true})
	if err != nil || len(got.GetListed()[dResponses].GetIds()) != 1 || len(got.GetErrors()) != 0 {
		t.Fatalf("keyless listing: %v, %v", got, err)
	}
}

func TestAccountsAndBridgesCannotBeKeyless(t *testing.T) {
	f := newProvidedFixture(t)
	f.reject("invalid", "provider.save", &apppb.SaveProvider{Id: pid, Name: "Account", Kind: apppb.ProviderKind_PROVIDER_KIND_ACCOUNT, NoKey: true})
	f.reject("invalid", "provider.save", &apppb.SaveProvider{Id: pid, Name: "Bridge", Kind: apppb.ProviderKind_PROVIDER_KIND_BRIDGE, Node: keywire.NodeID{7}.String(), Engine: "gate", NoKey: true})
}

func TestAKeylessEndpointCanBecomeABridgeWithoutSupplyingAKey(t *testing.T) {
	f := newProvidedFixture(t)
	f.must("provider.save", keyless())
	keyed := keyless()
	keyed.NoKey = false
	f.reject("invalid", "provider.save", keyed)
	f.must("provider.save", &apppb.SaveProvider{Id: pid, Name: "Bridge", Kind: apppb.ProviderKind_PROVIDER_KIND_BRIDGE, Node: keywire.NodeID{7}.String(), Engine: "gate"})
	row := f.providerRow()
	if key := f.heldKey(pid); row.GetKind() != apppb.ProviderKind_PROVIDER_KIND_BRIDGE || row.GetNoKey() || key == "" || key == noKeySecret {
		t.Fatalf("bridge did not receive its generated key: %v", row)
	}
}

func TestSwitchingToAKeyDoesNotListWithThePlaceholder(t *testing.T) {
	f := newProvidedFixture(t)
	srv, asked := modelsServer(t, secret)
	saved := keyless()
	saved.Target = rootOf(srv, "")
	f.must("provider.save", saved)
	ask := &apppb.ListProviderModels{Id: pid, Target: saved.Target, Dialects: []string{dResponses, "openai.chat_completions"}}
	_, err := f.listModels(ask)
	var rejection *state.Rejection
	if !errors.As(err, &rejection) || rejection.Code != "invalid" || asked.Load() != 0 {
		t.Fatalf("missing key: %v, requests %d", err, asked.Load())
	}
	ask.Secret = secret
	got, err := f.listModels(ask)
	if err != nil || len(got.GetListed()) != 2 || len(got.GetErrors()) != 0 || asked.Load() != 1 {
		t.Fatalf("supplied key: %v, %v, requests %d", got, err, asked.Load())
	}
}
