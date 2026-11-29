package app

// Remove these conversion tests with the conversion.

import (
	"context"
	"slices"
	"testing"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

// oldEndpoint is a provider row as kept before targets: its URLs and
// models in fields the Provider no longer has.
func oldEndpoint(t *testing.T, id, anthropic, openai string, models ...string) []byte {
	b, err := proto.Marshal(&apppb.Provider{Id: id, Name: id, Kind: apppb.ProviderKind_PROVIDER_KIND_ENDPOINT})
	if err != nil {
		t.Fatal(err)
	}
	add := func(num protowire.Number, s string) {
		b = protowire.AppendTag(b, num, protowire.BytesType)
		b = protowire.AppendString(b, s)
	}
	if anthropic != "" {
		add(4, anthropic)
	}
	if openai != "" {
		add(5, openai)
	}
	for _, m := range models {
		add(12, m)
	}
	return b
}

func TestProvidersKeptBeforeTargetsAreConverted(t *testing.T) {
	f := newProvidedFixture(t)
	ctx := context.Background()
	if err := f.app.srv.Update(ctx, func(tx state.Tx) error {
		if err := tx.Put(providers, "deepseek", oldEndpoint(t, "deepseek", "https://api.deepseek.com/anthropic", "", "deepseek-chat")); err != nil {
			return err
		}
		return tx.Put(providers, "relay", oldEndpoint(t, "relay", "https://relay.example/claude", "https://relay.example/v1"))
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.app.convertLegacyProviders(ctx); err != nil {
		t.Fatal(err)
	}
	row := func(id string) *apppb.Provider {
		p := &apppb.Provider{}
		if err := proto.Unmarshal(f.rows(providers)[id], p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	ds := row("deepseek")
	if ds.GetTarget().GetCatalog().GetProvider() != "deepseek" || !slices.Equal(ds.GetDialects(), []string{"anthropic.messages"}) ||
		!slices.Equal(ds.GetModels()["anthropic.messages"].GetIds(), []string{"deepseek-chat"}) || len(ds.ProtoReflect().GetUnknown()) != 0 || len(ds.GetTarget().GetCatalog().GetEndpoints()) != 1 {
		t.Errorf("deepseek converted to %v", ds)
	}
	r := row("relay").GetTarget().GetManual()
	if r.GetBaseUrl() != "https://relay.example/claude" || r.GetBases()["openai.responses"].GetBaseUrl() != "https://relay.example/v1" {
		t.Errorf("relay converted to %v", r)
	}
	if _, err := resolveTarget(row("relay").GetTarget(), row("relay").GetDialects()); err != nil {
		t.Errorf("relay's target does not resolve: %v", err)
	}
}
