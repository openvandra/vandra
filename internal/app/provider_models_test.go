package app

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"github.com/Bowl42/vandra/internal/app/internal/prices"
	"google.golang.org/protobuf/proto"
)

// modelsServer answers the model lists of both dialects' publishers at
// a relay's root, to the key given in every way each takes one, and
// counts what reaches it.
func modelsServer(t *testing.T, key string) (*httptest.Server, *atomic.Int32) {
	var asked atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		anthropic := r.Header.Get("anthropic-version") != ""
		if r.Header.Get("Authorization") != "Bearer "+key || anthropic && r.Header.Get("x-api-key") != key {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.URL.Path == "/v1/models" && anthropic:
			_, _ = w.Write([]byte(`{"data":[{"id":"claude-b","type":"model"},{"id":"claude-a","type":"model"},{"id":"bad id","type":"model"}],"has_more":false}`))
		case r.URL.Path == "/v1/models":
			_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"gpt-x","object":"model"}]}`))
		case r.URL.Path == "/elsewhere/v1/models":
			http.Redirect(w, r, "https://other.example/models", http.StatusFound)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &asked
}

// rootOf is a relay at srv's root, as saved and as asked about.
func rootOf(srv *httptest.Server, path string) *apppb.ProviderTarget {
	return manualTarget(srv.URL+path, apppb.BaseMode_BASE_MODE_ROOT)
}

func (f *fixture) listModels(m *apppb.ListProviderModels) (*apppb.ProviderModelList, error) {
	b, err := providerModelLister{f.app}.Query(f.ctx, keywire.Peer{Role: keywire.RoleOwner}, mustMarshal(m))
	if err != nil {
		return nil, err
	}
	out := &apppb.ProviderModelList{}
	return out, proto.Unmarshal(b, out)
}

func TestASavedEndpointListsItsModels(t *testing.T) {
	f := newProvidedFixture(t)
	srv, _ := modelsServer(t, secret)
	saved := endpoint()
	saved.Target = rootOf(srv, "")
	f.must("provider.save", saved)
	got, err := f.listModels(&apppb.ListProviderModels{Id: pid, Target: saved.Target, Dialects: saved.Dialects})
	if err != nil || !slices.Equal(got.GetListed()[dMessages].GetIds(), []string{"claude-a", "claude-b"}) ||
		!slices.Equal(got.GetListed()[dResponses].GetIds(), []string{"gpt-x"}) || len(got.GetErrors()) != 0 {
		t.Fatalf("listed %v, %v", got, err)
	}
	// A key being typed in, before it is saved.
	got, err = f.listModels(&apppb.ListProviderModels{Target: saved.Target, Dialects: []string{dMessages}, Secret: "sk-other"})
	if err != nil || got.GetErrors()[dMessages] != "HTTP 401" || len(got.GetListed()) != 0 {
		t.Fatalf("a wrong key listed %v, %v", got, err)
	}
}

func TestASavedKeyGoesOnlyWhereItIsSaved(t *testing.T) {
	f := newProvidedFixture(t)
	srv, asked := modelsServer(t, secret)
	saved := endpoint()
	saved.Target, saved.Dialects = rootOf(srv, ""), []string{dMessages}
	f.must("provider.save", saved)
	f.must("provider.save", &apppb.SaveProvider{Id: "accountaaaaaaaaaaaaaaaaaaa", Name: "Mine", Kind: apppb.ProviderKind_PROVIDER_KIND_ACCOUNT, Secret: secret})
	for name, m := range map[string]*apppb.ListProviderModels{
		"another URL":  {Id: pid, Target: rootOf(srv, "/elsewhere"), Dialects: []string{dMessages}},
		"another mode": {Id: pid, Target: manualTarget(srv.URL, apppb.BaseMode_BASE_MODE_EXACT), Dialects: []string{dMessages}},
		"an account":   {Id: "accountaaaaaaaaaaaaaaaaaaa", Target: saved.Target, Dialects: []string{dMessages}},
		"no such one":  {Id: "missingaaaaaaaaaaaaaaaaaaa", Target: saved.Target, Dialects: []string{dMessages}},
		"no target":    {Id: pid, Dialects: []string{dMessages}},
	} {
		_, err := f.listModels(m)
		if r := (*state.Rejection)(nil); !errors.As(err, &r) || r.Code != "invalid" {
			t.Errorf("%s: %v", name, err)
		}
	}
	if asked.Load() != 0 {
		t.Fatalf("the key was sent %d times", asked.Load())
	}
	// Nor after a redirect, with a key given.
	got, err := f.listModels(&apppb.ListProviderModels{Target: rootOf(srv, "/elsewhere"), Dialects: []string{dResponses}, Secret: secret})
	if err != nil || got.GetErrors()[dResponses] != "HTTP 302" {
		t.Fatalf("followed a redirect: %v, %v", got, err)
	}
}

// An endpoint's models are listed by the Node itself, and offered while
// none are chosen; a listing that fails, as with a key changed to a wrong
// one, keeps the last. What each Node lists is not shared.
func TestAnEndpointsModelsAreListedAndKept(t *testing.T) {
	f := newProvidedFixture(t)
	srv, asked := modelsServer(t, secret)
	saved := endpoint()
	saved.Target = rootOf(srv, "")
	c, err := prices.FromModelsDev([]byte(`{"openai":{"models":{"gpt-x":{"family":"gpt","cost":{"input":1,"output":2}}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	f.app.prices.Store(prices.New(c))
	f.must("provider.save", saved)
	before := providerSum(f.providerRow(), []byte(secret))
	failed := map[string]time.Time{}
	if next := f.app.listDue(f.ctx, failed); next != listEvery {
		t.Fatalf("next listing in %v", next)
	}
	p := f.providerRow()
	if !slices.Equal(p.GetListed()[dMessages].GetIds(), []string{"claude-a", "claude-b"}) || !slices.Equal(modelsFor(p, dResponses), []string{"gpt-x"}) || p.GetListedMs() == 0 {
		t.Fatalf("listed %v", p)
	}
	if p.GetFamilies()["gpt-x"] != "gpt" || len(p.GetFamilies()) != 1 {
		t.Fatalf("families %v", p.GetFamilies())
	}
	if !bytes.Equal(providerSum(p, []byte(secret)), before) {
		t.Fatal("what was listed changed the shared provider")
	}
	// Prices that name another family name it at once, without listing.
	c, err = prices.FromModelsDev([]byte(`{"anthropic":{"models":{"claude-a":{"family":"claude-x","cost":{"input":1,"output":2}}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	f.app.prices.Store(prices.New(c))
	n := asked.Load()
	f.app.listDue(f.ctx, failed)
	if asked.Load() != n {
		t.Fatal("listed again before it was due")
	}
	if fams := f.providerRow().GetFamilies(); len(fams) != 1 || fams["claude-a"] != "claude-x" {
		t.Fatalf("families after the prices changed %v", fams)
	}
	saved.Secret = "sk-wrong-key-0123456789"
	f.must("provider.save", saved)
	if next := f.app.listDue(f.ctx, failed); next != listRetry {
		t.Fatalf("a failed listing is tried again in %v", next)
	}
	p = f.providerRow()
	if !slices.Equal(p.GetListed()[dResponses].GetIds(), []string{"gpt-x"}) || p.GetListedMs() != 0 {
		t.Fatalf("a failed listing left %v", p)
	}
}

func TestANewKeyIsNotListedWithTheOldTarget(t *testing.T) {
	f := newProvidedFixture(t)
	old, oldAsked := modelsServer(t, secret)
	moved, _ := modelsServer(t, "sk-test-4444444444444444mnop")
	saved := endpoint()
	saved.Target = rootOf(old, "")
	f.must("provider.save", saved)
	// The save moving it, with a new key, lands after the endpoints due
	// were read.
	endpointsRead = func() {
		endpointsRead = func() {}
		saved.Target, saved.Secret = rootOf(moved, ""), "sk-test-4444444444444444mnop"
		f.must("provider.save", saved)
	}
	t.Cleanup(func() { endpointsRead = func() {} })
	f.app.listDue(f.ctx, map[string]time.Time{})
	if oldAsked.Load() != 0 {
		t.Fatalf("the old target was asked %d times", oldAsked.Load())
	}
	if p := f.providerRow(); !slices.Equal(p.GetListed()[dResponses].GetIds(), []string{"gpt-x"}) {
		t.Fatalf("listed %v", p)
	}
}

// A save that would come between reading an endpoint's row and its key
// waits until both are read.
func TestAListingReadsAnEndpointAndItsKeyAtOnce(t *testing.T) {
	f := newProvidedFixture(t)
	var keys []string
	old := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		keys = append(keys, r.Header.Get("Authorization"))
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(old.Close)
	saved := endpoint()
	saved.Target, saved.Dialects = rootOf(old, ""), []string{dResponses}
	f.must("provider.save", saved)
	moved := endpoint()
	moved.Target, moved.Dialects, moved.Secret = manualTarget("https://moved.example/", apppb.BaseMode_BASE_MODE_ROOT), saved.Dialects, "sk-test-6666666666666666uvwx"
	done := make(chan error, 1)
	endpointRowRead = func() {
		endpointRowRead = func() {}
		go func() { done <- f.do("provider.save", moved) }()
		time.Sleep(50 * time.Millisecond)
	}
	t.Cleanup(func() { endpointRowRead = func() {} })
	f.app.listDue(f.ctx, map[string]time.Time{})
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if slices.Contains(keys, "Bearer "+moved.Secret) {
		t.Fatalf("the old target was sent the new key: %v", keys)
	}
}

// A save of a new key that does not commit leaves the endpoint the key
// its target was saved with, and what it wrote is removed, wherever the
// Node keeps its keys; one that commits has the key it replaced removed.
func TestAKeyASaveDidNotCommitIsNeitherUsedNorKept(t *testing.T) {
	secrets := filepath.Join(t.TempDir(), "vandra[1]", "secrets")
	f := waitModels(t, newFixtureWith(t, func(g *gate) Agent { return providedGate{modeledGate{g}} }, func(a *App) { a.Secrets = secrets }))
	f.must("provider.save", endpoint())
	kept := f.keysKept()
	if len(kept) != 1 {
		t.Fatalf("keys kept %v", kept)
	}
	moved := endpoint()
	moved.Target, moved.Secret = manualTarget("https://moved.example/", apppb.BaseMode_BASE_MODE_ROOT), "sk-test-7777777777777777yzab"
	keyWritten = func() error { return errors.New("injected") }
	t.Cleanup(func() { keyWritten = func() error { return nil } })
	if err := f.do("provider.save", moved); err == nil {
		t.Fatal("the save committed")
	}
	keyWritten = func() error { return nil }
	p, key, err := f.app.endpointKey(f.ctx, pid)
	if err != nil || p.GetTarget().GetManual().GetBaseUrl() != "https://relay.example/" || key != secret {
		t.Fatalf("after a save that failed: %v %q, %v", p.GetTarget(), key, err)
	}
	f.eventually("the key written removed", func() bool { return slices.Equal(f.keysKept(), kept) })
	f.must("provider.save", moved)
	f.eventually("the key replaced removed", func() bool {
		k := f.keysKept()
		return len(k) == 1 && k[0] != kept[0] && k[0] == filepath.Base(f.keyPath(pid))
	})
}
