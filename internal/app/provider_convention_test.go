package app

import (
	"slices"
	"testing"

	"github.com/Bowl42/modelwire/catalog"
	"github.com/Bowl42/modelwire/upstream"
)

func TestCompatibleCatalogListings(t *testing.T) {
	srv, asked := modelsServer(t, secret)
	const chat = "openai.chat_completions"
	bearer := []catalog.Auth{{Kind: "bearer"}}
	u := &upstream.Upstream{Dialects: []*upstream.Dialect{
		{Name: dMessages, BaseURL: srv.URL, Auth: []catalog.Auth{{Kind: "header", Name: "x-api-key"}, {Kind: "bearer"}}},
		{Name: dResponses, BaseURL: srv.URL + "/v1", Auth: bearer},
		{Name: chat, BaseURL: srv.URL + "/v1", Auth: bearer},
	}}
	ds := []string{dMessages, dResponses, chat}
	listed, _, failed := listDialects(t.Context(), u, ds, secret)
	if len(failed) != 0 || !slices.Equal(listed[dMessages], []string{"claude-a", "claude-b"}) ||
		!slices.Equal(listed[chat], []string{"gpt-x"}) || !slices.Equal(listed[dResponses], listed[chat]) || asked.Load() != 2 {
		t.Fatalf("listed %v, errors %v, requests %d", listed, failed, asked.Load())
	}
	u.Dialects[0].Models.How = upstream.ModelsNone
	listed, _, failed = listDialects(t.Context(), u, ds, "wrong")
	if len(listed) != 0 || len(failed) != 3 || asked.Load() != 3 {
		t.Fatalf("listed %v, errors %v, requests %d", listed, failed, asked.Load())
	}
	for _, d := range []string{dResponses, chat} {
		if err := failed[d]; err == nil || err.Error() != "HTTP 401" {
			t.Errorf("%s: %v", d, err)
		}
	}
}
