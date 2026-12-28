package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Bowl42/modelwire/neutral"
	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/prices"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestProviderModelModesAndPatterns(t *testing.T) {
	p := &apppb.Provider{
		Listed: map[string]*apppb.ModelIds{
			dMessages: {Ids: []string{
				"claude-opus-4-6",
				"claude-sonnet-4-5",
				"gpt-5.4",
				"qwen/qwen3:free",
				"freedom-7b",
				"glm-5-free",
			}},
		},
	}

	// ALL mode exposes all upstream models.
	p.ModelMode = apppb.ProviderModelMode_PROVIDER_MODEL_MODE_ALL
	if got := modelsFor(p, dMessages); len(got) != 6 {
		t.Fatalf("all mode = %v, want 6", got)
	}

	// FREE mode uses authoritative model_meta pricing first, then falls back to id word heuristic.
	p.ModelMeta = map[string]*apppb.ProviderModelMeta{
		"gpt-5.4":    {Free: true, Price: "Free"},
		"glm-5-free": {Free: false, Price: "$1 / $2"},
	}
	p.ModelMode = apppb.ProviderModelMode_PROVIDER_MODEL_MODE_FREE
	if got := modelsFor(p, dMessages); !slices.Equal(got, []string{"gpt-5.4", "qwen/qwen3:free"}) {
		t.Fatalf("free mode with meta = %v", got)
	}
	p.ModelMeta = nil

	// Without meta, FREE mode falls back to word-matched free models (never freedom-7b).
	if got := modelsFor(p, dMessages); !slices.Equal(got, []string{"qwen/qwen3:free", "glm-5-free"}) {
		t.Fatalf("free mode = %v", got)
	}

	// NONE mode exposes nothing.
	p.ModelMode = apppb.ProviderModelMode_PROVIDER_MODEL_MODE_NONE
	if got := modelsFor(p, dMessages); len(got) != 0 {
		t.Fatalf("none mode = %v, want empty", got)
	}

	// PICKED mode combines explicit picks + glob + regex + free: patterns without duplicates.
	p.ModelMode = apppb.ProviderModelMode_PROVIDER_MODEL_MODE_PICKED
	p.Models = map[string]*apppb.ModelIds{
		dMessages: {Ids: []string{"claude-opus-4-6"}},
	}
	p.ModelPatterns = []string{"*claude*", "re:^gpt-5", "free:*glm*"}
	want := []string{"claude-opus-4-6", "claude-sonnet-4-5", "gpt-5.4", "glm-5-free"}
	if got := modelsFor(p, dMessages); !slices.Equal(got, want) {
		t.Fatalf("picked+patterns = %v, want %v", got, want)
	}

	// Invalid regex pattern is rejected on save.
	f := newProvidedFixture(t)
	bad := endpoint()
	bad.ModelMode = apppb.ProviderModelMode_PROVIDER_MODEL_MODE_PICKED
	bad.ModelPatterns = []string{"re:[unclosed"}
	f.reject("invalid", "provider.save", bad)
}

func TestBuildModelMetaMergesObservedAndCatalog(t *testing.T) {
	cat, err := modelCatalog()
	if err != nil {
		t.Fatal(err)
	}
	cw := 128000
	think := true
	observed := map[string]neutral.ModelInfo{
		"custom/zero-priced": {
			ID:            "custom/zero-priced",
			DisplayName:   "Zero Priced Model",
			OwnedBy:       "x-ai",
			Created:       1750000000,
			ContextWindow: &cw,
			Thinking:      &think,
			Lifecycle:     "deprecated",
			Prices:        map[string]string{"text_in": "0", "text_out": "0"},
		},
		"custom/paid-free-name:free": {
			ID:     "custom/paid-free-name:free",
			Prices: map[string]string{"text_in": "0.000002", "text_out": "0.000006"},
		},
	}
	meta := buildModelMeta(
		[]string{"custom/zero-priced", "custom/paid-free-name:free", "claude-sonnet-4-5", "mystery:free"},
		nil,
		observed,
		"",
		cat,
		prices.Embedded,
	)
	zp := meta["custom/zero-priced"]
	if zp == nil || !zp.GetFree() || zp.GetPrice() != "Free" || zp.GetPublisher() != "xai" ||
		zp.GetCreatedMs() != 1750000000000 || zp.GetContextWindow() != 128000 || !zp.GetThinking() || !zp.GetDeprecated() {
		t.Fatalf("zero-priced meta = %v", zp)
	}
	paid := meta["custom/paid-free-name:free"]
	if paid == nil || paid.GetFree() || paid.GetPrice() != "$2 / $6" {
		t.Fatalf("paid meta = %v", paid)
	}
	claude := meta["claude-sonnet-4-5"]
	if claude == nil || claude.GetPublisher() != "anthropic" || claude.GetContextWindow() == 0 || claude.GetPrice() == "" {
		t.Fatalf("catalog claude meta = %v", claude)
	}
	heur := meta["mystery:free"]
	if heur == nil || !heur.GetFree() || heur.GetPrice() != "Free" {
		t.Fatalf("heuristic free meta = %v", heur)
	}
}

func TestBuildModelMetaRecomputesHeuristicFreeAfterPriceTableRefresh(t *testing.T) {
	cat, err := modelCatalog()
	if err != nil {
		t.Fatal(err)
	}
	id := "acme:free"
	obsIDOnly := map[string]neutral.ModelInfo{id: {ID: id}}
	obsFree := map[string]neutral.ModelInfo{
		id: {ID: id, Prices: map[string]string{"text_in": "0", "text_out": "0"}},
	}

	// Step 1: endpoint returns only the model id and the price table has no entry;
	// heuristic marks it Free without ObservedPrice.
	initial := buildModelMeta([]string{id}, nil, obsIDOnly, "openai", cat, prices.New(nil))
	if m := initial[id]; m == nil || !m.GetFree() || m.GetPrice() != "Free" || m.GetObservedPrice() {
		t.Fatalf("step 1 heuristic meta = %v", m)
	}

	// Step 2: a price-table refresh supplies a positive price for the same id.
	// Both a catalog-only refresh (observed=nil) and a subsequent id-only live
	// refresh must replace the heuristic Free label with the catalog price.
	dev, err := prices.FromModelsDev([]byte(`{"openai":{"models":{"acme:free":{"cost":{"input":2,"output":6}}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	updatedPrices := prices.New(dev)
	afterPriceRefresh := buildModelMeta([]string{id}, initial, nil, "openai", cat, updatedPrices)
	if m := afterPriceRefresh[id]; m == nil || m.GetFree() || m.GetPrice() != "$2 / $6" {
		t.Fatalf("step 2 catalog refresh meta = %v", m)
	}
	afterIDOnlyRefresh := buildModelMeta([]string{id}, initial, obsIDOnly, "openai", cat, updatedPrices)
	if m := afterIDOnlyRefresh[id]; m == nil || m.GetFree() || m.GetPrice() != "$2 / $6" {
		t.Fatalf("step 2 id-only live refresh meta = %v", m)
	}

	// Conversely, an endpoint-observed zero price survives a catalog-only refresh.
	observedFree := buildModelMeta([]string{id}, nil, obsFree, "openai", cat, prices.New(nil))
	if m := observedFree[id]; m == nil || !m.GetFree() || m.GetPrice() != "Free" || !m.GetObservedPrice() {
		t.Fatalf("observed free meta = %v", m)
	}
	kept := buildModelMeta([]string{id}, observedFree, nil, "openai", cat, updatedPrices)
	if m := kept[id]; m == nil || !m.GetFree() || m.GetPrice() != "Free" || !m.GetObservedPrice() {
		t.Fatalf("observed free should survive catalog refresh: %v", m)
	}
}

func TestEmptyModelSelectionsDoNotFallBackToAgentPaidModels(t *testing.T) {
	var mu sync.Mutex
	upstream := []string{"qwen:free", "paid-model"}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		list := slices.Clone(upstream)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		data := make([]map[string]string, 0, len(list))
		for _, id := range list {
			data = append(data, map[string]string{"id": id})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": data})
	}))
	defer srv.Close()

	f := newProvidedFixture(t)

	// 1. Usage-only (NONE) endpoint must expose zero models and reject default
	// model selection instead of borrowing the agent's paid model ("big").
	noneEp := endpoint()
	noneEp.Target = rootOf(srv, "")
	noneEp.ModelMode = apppb.ProviderModelMode_PROVIDER_MODEL_MODE_NONE
	f.must("provider.save", noneEp)
	if err := f.app.srv.Update(f.ctx, func(tx state.Tx) error {
		p, err := loadProvider(tx, pid)
		if err != nil {
			return err
		}
		got, _, err := f.app.providerModels(tx, "gate", p, dResponses)
		if err != nil {
			return err
		}
		if len(got) != 0 {
			t.Fatalf("NONE providerModels = %v, want empty", got)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.reject("invalid", "session.create", &apppb.CreateSession{
		Agent: "gate", Id: sid, Title: "t", Cwd: t.TempDir(), Provider: pid,
	})

	// 2. FREE endpoint starts with one free model; after refresh removes the
	// last free model, providerModels stays empty and does not fall back to "big".
	freeEp := endpoint()
	freeEp.Target = rootOf(srv, "")
	freeEp.ModelMode = apppb.ProviderModelMode_PROVIDER_MODEL_MODE_FREE
	f.must("provider.save", freeEp)
	if _, err := (providerModelsRefresher{f.app}).Query(f.ctx, keywire.Peer{Role: keywire.RoleMember}, mustMarshal(&apppb.RefreshProviderModels{Id: pid})); err != nil {
		t.Fatalf("first free refresh: %v", err)
	}
	if err := f.app.srv.Update(f.ctx, func(tx state.Tx) error {
		p, err := loadProvider(tx, pid)
		if err != nil {
			return err
		}
		got, _, err := f.app.providerModels(tx, "gate", p, dResponses)
		if err != nil {
			return err
		}
		if len(got) != 1 || got[0].GetId() != "qwen:free" {
			t.Fatalf("FREE providerModels before removal = %v, want [qwen:free]", got)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	upstream = []string{"paid-model"}
	mu.Unlock()
	if _, err := (providerModelsRefresher{f.app}).Query(f.ctx, keywire.Peer{Role: keywire.RoleMember}, mustMarshal(&apppb.RefreshProviderModels{Id: pid})); err != nil {
		t.Fatalf("second free refresh: %v", err)
	}
	if err := f.app.srv.Update(f.ctx, func(tx state.Tx) error {
		p, err := loadProvider(tx, pid)
		if err != nil {
			return err
		}
		got, _, err := f.app.providerModels(tx, "gate", p, dResponses)
		if err != nil {
			return err
		}
		if len(got) != 0 {
			t.Fatalf("FREE providerModels after last free model removed = %v, want empty", got)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.reject("invalid", "session.create", &apppb.CreateSession{
		Agent: "gate", Id: sid, Title: "t", Cwd: t.TempDir(), Provider: pid,
	})
}

func TestProviderRefreshModelsDiffAndPAT(t *testing.T) {
	var mu sync.Mutex
	anthModels := []string{"claude-a", "claude-b"}
	openaiModels := []string{"gpt-x"}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		aList := slices.Clone(anthModels)
		oList := slices.Clone(openaiModels)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("x-api-key") == secret {
			data := make([]map[string]string, 0, len(aList))
			for _, id := range aList {
				data = append(data, map[string]string{"id": id})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
			return
		}
		if r.Header.Get("Authorization") == "Bearer "+secret {
			data := make([]map[string]string, 0, len(oList))
			for _, id := range oList {
				data = append(data, map[string]string{"id": id})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": data})
			return
		}
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	}))
	defer srv.Close()

	f := newProvidedFixture(t)
	saved := endpoint()
	saved.Target = rootOf(srv, "")
	f.must("provider.save", saved)

	// First refresh populates Listed and persists it to store.
	raw, err := (providerModelsRefresher{f.app}).Query(f.ctx, keywire.Peer{Role: keywire.RoleMember}, mustMarshal(&apppb.RefreshProviderModels{Id: pid}))
	if err != nil {
		t.Fatalf("first refresh: %v", err)
	}
	var first apppb.RefreshedProviderModels
	if err := proto.Unmarshal(raw, &first); err != nil {
		t.Fatal(err)
	}
	if len(first.GetResults()) != 1 || first.GetResults()[0].GetCount() != 3 || len(first.GetResults()[0].GetAdded()) != 0 {
		t.Fatalf("first refresh = %v", &first)
	}

	// Upstream adds claude-c and drops claude-a; second refresh reports exact diff.
	mu.Lock()
	anthModels = []string{"claude-b", "claude-c"}
	mu.Unlock()

	raw, err = (providerModelsRefresher{f.app}).Query(f.ctx, keywire.Peer{Role: keywire.RoleMember}, mustMarshal(&apppb.RefreshProviderModels{}))
	if err != nil {
		t.Fatalf("second refresh: %v", err)
	}
	var second apppb.RefreshedProviderModels
	if err := proto.Unmarshal(raw, &second); err != nil {
		t.Fatal(err)
	}
	r := second.GetResults()[0]
	if !slices.Equal(r.GetAdded(), []string{"claude-c"}) || !slices.Equal(r.GetRemoved(), []string{"claude-a"}) {
		t.Fatalf("diff = added:%v removed:%v", r.GetAdded(), r.GetRemoved())
	}
	if got := f.providerRow().GetListed()[dMessages].GetIds(); !slices.Equal(got, []string{"claude-b", "claude-c"}) {
		t.Fatalf("persisted listed = %v", got)
	}

	// PAT authorization: READ is forbidden, MANAGE succeeds.
	h := f.app.APIHandler()
	call := func(tok string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/"+providerRefreshModelsCommand, strings.NewReader(`{}`))
		req.RemoteAddr = "127.0.0.1:12345"
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	netRead, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope(), time.Hour)
	netManage, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_MANAGE, networkScope(), time.Hour)
	if rec := call(netRead); rec.Code != http.StatusForbidden {
		t.Fatalf("net-read refreshModels: status %d, want 403", rec.Code)
	}
	if rec := call(netManage); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), pid) {
		t.Fatalf("net-manage refreshModels: status %d (%s)", rec.Code, rec.Body.String())
	}
}

func TestProviderModelModeAndPatternsSyncAcrossNodes(t *testing.T) {
	one, two, _ := newSharingNodes(t)
	saved := endpoint()
	saved.ModelMode = apppb.ProviderModelMode_PROVIDER_MODEL_MODE_PICKED
	saved.ModelPatterns = []string{"*claude*", "re:^gpt-5"}
	two.must("provider.save", saved)

	one.eventually("one receives model_mode and model_patterns from two", func() bool {
		b, ok := one.rows(providers)[pid]
		if !ok {
			return false
		}
		p := &apppb.Provider{}
		return proto.Unmarshal(b, p) == nil &&
			p.GetModelMode() == apppb.ProviderModelMode_PROVIDER_MODEL_MODE_PICKED &&
			slices.Equal(p.GetModelPatterns(), []string{"*claude*", "re:^gpt-5"})
	})
}

func TestMergeModelInfoPreservesPricingFromLaterDialect(t *testing.T) {
	cat, err := modelCatalog()
	if err != nil {
		t.Fatal(err)
	}
	id := "custom/paid-free-name:free"
	cw := 64000
	merged := mergeModelInfo(
		neutral.ModelInfo{ID: id},
		neutral.ModelInfo{
			ID:            id,
			DisplayName:   "Paid Free Name",
			ContextWindow: &cw,
			Prices:        map[string]string{"text_in": "0.000001", "text_out": "0.000003"},
		},
	)
	meta := buildModelMeta([]string{id}, nil, map[string]neutral.ModelInfo{id: merged}, "", cat, prices.New(nil))
	got := meta[id]
	if got == nil || got.GetFree() || !got.GetObservedPrice() || got.GetPrice() != "$1 / $3" || got.GetContextWindow() != 64000 {
		t.Fatalf("merged meta = %v, want paid ($1 / $3) with observed pricing", got)
	}
}

func TestProviderRefreshModelsBoundsConcurrentRequests(t *testing.T) {
	var inFlight, peak atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cur := inFlight.Add(1)
		for {
			prev := peak.Load()
			if cur <= prev || peak.CompareAndSwap(prev, cur) {
				break
			}
		}
		time.Sleep(30 * time.Millisecond)
		inFlight.Add(-1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"claude-a"}]}`))
	}))
	defer srv.Close()

	f := newProvidedFixture(t)
	ids := []string{
		"sessionaaaaaaaaaaaaaaaaaaa",
		"sessionbaaaaaaaaaaaaaaaaaa",
		"sessioncaaaaaaaaaaaaaaaaaa",
		"sessiondaaaaaaaaaaaaaaaaaa",
		"sessioneaaaaaaaaaaaaaaaaaa",
		"sessionfaaaaaaaaaaaaaaaaaa",
	}
	for _, id := range ids {
		saved := endpoint()
		saved.Id = id
		saved.Name = "EP-" + id[:4]
		saved.Target = rootOf(srv, "")
		saved.Dialects = []string{dMessages}
		f.must("provider.save", saved)
	}

	var wg sync.WaitGroup
	errs := make(chan error, 3)
	for range 3 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := (providerModelsRefresher{f.app}).Query(
				f.ctx,
				keywire.Peer{Role: keywire.RoleMember},
				mustMarshal(&apppb.RefreshProviderModels{}),
			)
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent refresh error: %v", err)
		}
	}
	if got := peak.Load(); got > maxRefreshParallel {
		t.Fatalf("peak concurrent upstream requests = %d, want <= %d", got, maxRefreshParallel)
	}
	if got := peak.Load(); got < 2 {
		t.Fatalf("expected concurrent refreshes to overlap, peak = %d", got)
	}
}
