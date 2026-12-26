//go:build pireal

package pi

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
)

func TestRealExtensionProviderDiscovery(t *testing.T) {
	a := realAgent(t)
	home := os.Getenv("PI_CODING_AGENT_DIR")
	dir := filepath.Join(home, "extensions")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(fakeModel))
	defer srv.Close()
	path := filepath.Join(dir, "demo.ts")
	extension := fmt.Sprintf(`export default function(pi) {
  pi.registerProvider("demo-ext", {
    name: "Demo", baseUrl: %q, api: "openai-completions", apiKey: "none",
    models: [{ id: "one", name: "Sample extension", reasoning: true, input: ["text"],
      cost: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0 }, contextWindow: 65536, maxTokens: 1024 }]
  });
}`, srv.URL+"/v1")
	if err := os.WriteFile(path, []byte(extension), 0600); err != nil {
		t.Fatal(err)
	}
	ctx := ctxFor(t)
	models := func(want ...string) {
		t.Helper()
		catalog, err := a.ModelCatalog(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, p := range catalog.GetOwnProviders() {
			got = append(got, p.GetModels()...)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("offered %v, want %v", got, want)
		}
	}
	models("fake/fake-1")
	discover, ok := a.(app.ModelDiscoverer)
	if !ok {
		t.Fatal("the picker cannot discover extension providers")
	}
	if err := discover.DiscoverModels(ctx); err != nil {
		t.Fatal(err)
	}
	models("fake/fake-1", "demo-ext/one")
	// A model from models.json must not linger with the extension models.
	if err := os.Remove(filepath.Join(home, "models.json")); err != nil {
		t.Fatal(err)
	}
	models("demo-ext/one")
	account, _, err := a.Account(ctx)
	if err != nil || !strings.Contains(account.GetLabel(), "demo-ext") {
		t.Fatalf("extension account %v: %v", account, err)
	}
	s := realSession(t, levelAsk)
	s.Model = "demo-ext/one"
	s = turnOn(t, a, s, &recorder{}, "hello")
	if got := transcript(t, a, s); !slices.Equal(got, []string{"user:hello", "agent:Heard: hello"}) {
		t.Fatalf("extension turn: %v", got)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if local, ok := a.(*Agent); ok {
		local.mu.Lock()
		local.extensionsUntil = time.Time{}
		local.mu.Unlock()
		// With no explicit rediscovery, losing an extension must still
		// invalidate sign-in. A failed probe may keep the old list only.
		cmd := local.Command
		local.Command = filepath.Join(home, "probe")
		if err := os.WriteFile(local.Command, []byte(`#!/bin/sh
case " $* " in
    *" --no-extensions "*) exec "$REAL_PI" "$@" ;;
    *) exit 1 ;;
esac
`), 0700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("REAL_PI", cmd)
		if account, _, err := a.Account(ctx); err == nil || account != nil {
			t.Fatalf("stale account on failed probe: %v, %v", account, err)
		}
		models("demo-ext/one")
		local.Command = cmd
		if _, _, err := a.Account(ctx); !errors.Is(err, app.ErrSignedOut) {
			t.Fatalf("stale account without manual refresh: %v", err)
		}
	} else if err := discover.DiscoverModels(ctx); err != nil {
		t.Fatal(err)
	}
	models()
	if _, _, err := a.Account(ctx); !errors.Is(err, app.ErrSignedOut) {
		t.Fatalf("account after removing the extension: %v", err)
	}
}
