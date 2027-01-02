package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

type fakeProviderPlugin struct {
	sock string
	srv  *http.Server

	mu            sync.Mutex
	pluginID      string
	instanceID    string
	helperToken   string
	capabilities  []string
	catalog       []providerPluginCatalogEntry
	synced        []providerPluginSpec
	lastProxyAuth string
	lastProxyPath string
}

func startFakeProviderPlugin(t *testing.T, pluginID, instanceID, helperToken string, catalog []providerPluginCatalogEntry) *fakeProviderPlugin {
	t.Helper()
	dir, err := os.MkdirTemp("", "vp-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "p.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(sock, 0o600); err != nil {
		t.Fatal(err)
	}

	fp := &fakeProviderPlugin{
		sock:         sock,
		pluginID:     pluginID,
		instanceID:   instanceID,
		helperToken:  helperToken,
		capabilities: []string{"dialects", "presets", "models", "catalog", "proxy"},
		catalog:      slices.Clone(catalog),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/info", func(w http.ResponseWriter, _ *http.Request) {
		fp.mu.Lock()
		info := providerPluginInfo{
			Protocol:     providerPluginProtocol,
			ID:           fp.pluginID,
			Name:         "Fake Provider Plugin",
			InstanceID:   fp.instanceID,
			Ready:        true,
			Token:        fp.helperToken,
			Capabilities: slices.Clone(fp.capabilities),
		}
		fp.mu.Unlock()
		_ = json.NewEncoder(w).Encode(info)
	})
	mux.HandleFunc("GET /v1/presets", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"presets": []providerPluginPresetSpec{
				{
					ID:   "synthetic-coding-plan",
					Name: "Synthetic Coding Plan",
					Kind: "vendor",
					Chat: "https://coding.example/v1",
				},
			},
		})
	})
	mux.HandleFunc("GET /v1/catalog", func(w http.ResponseWriter, _ *http.Request) {
		fp.mu.Lock()
		entries := slices.Clone(fp.catalog)
		fp.mu.Unlock()
		_ = json.NewEncoder(w).Encode(providerPluginCatalogResponse{
			Providers: entries,
			UpdatedMs: time.Now().UnixMilli(),
		})
	})
	mux.HandleFunc("PUT /v1/providers", func(w http.ResponseWriter, r *http.Request) {
		var req providerPluginReconcileRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		fp.mu.Lock()
		fp.synced = slices.Clone(req.Providers)
		fp.mu.Unlock()
		ids := make([]string, 0, len(req.Providers))
		for _, p := range req.Providers {
			ids = append(ids, p.ID)
		}
		_ = json.NewEncoder(w).Encode(providerPluginReconcileResponse{Synced: len(ids), IDs: ids})
	})
	mux.HandleFunc("GET /v1/providers/{id}/models", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"providerId": r.PathValue("id"),
			"models": []map[string]any{
				{"id": "synth-pro"},
				{"id": "synth-fast"},
			},
		})
	})
	mux.HandleFunc("/v1/proxy/", func(w http.ResponseWriter, r *http.Request) {
		fp.mu.Lock()
		wantTok := fp.helperToken
		fp.lastProxyAuth = r.Header.Get("Authorization")
		fp.lastProxyPath = r.URL.Path
		fp.mu.Unlock()
		if wantTok != "" && r.Header.Get("Authorization") != "Bearer "+wantTok {
			http.Error(w, "bad helper token", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		_, _ = io.WriteString(w, "data: {\"via\":\"uds-tunnel\",\"path\":\""+r.URL.Path+"\"}\n\n")
		if flusher != nil {
			flusher.Flush()
		}
	})

	fp.srv = &http.Server{Handler: mux}
	go func() { _ = fp.srv.Serve(ln) }()
	t.Cleanup(func() {
		_ = fp.srv.Close()
		_ = ln.Close()
	})
	return fp
}

func (fp *fakeProviderPlugin) getSynced() []providerPluginSpec {
	fp.mu.Lock()
	defer fp.mu.Unlock()
	return slices.Clone(fp.synced)
}

func (fp *fakeProviderPlugin) rotate(instanceID, helperToken string) {
	fp.mu.Lock()
	fp.instanceID = instanceID
	fp.helperToken = helperToken
	fp.synced = nil
	fp.mu.Unlock()
}

type dialectOnlyAgent struct {
	*caller
	dialects []string
}

func (d dialectOnlyAgent) ProviderDialects() []string { return d.dialects }
func (d dialectOnlyAgent) ClaudeAccount() bool        { return false }

func TestProviderPluginMultiNodePinnedEgressAndExposures(t *testing.T) {
	fp := startFakeProviderPlugin(t, "egress-plug", "inst-1", "helper-tok-1", []providerPluginCatalogEntry{
		{
			ID:       "p-local",
			Name:     "Private Local Only",
			Dialects: []string{lMessages, lResponses, lChat},
			Models:   []string{"local-m1"},
			Exposure: "local_only",
		},
		{
			ID:       "p-net",
			Name:     "Pinned Egress Pool",
			Dialects: []string{lMessages, lResponses, lChat},
			Models:   []string{"pool-opus"},
			Exposure: "network_via_exit",
		},
		{
			ID:           "p-restricted",
			Name:         "Restricted Egress",
			Dialects:     []string{lChat},
			Models:       []string{"corp-m1"},
			Exposure:     "restricted",
			AllowedNodes: []string{"some-other-node"},
		},
		{
			ID:          "p-claude-pinned",
			Name:        "Claude Max Co-Pinned",
			Dialects:    []string{lMessages},
			Models:      []string{"claude-opus-4-6"},
			Exposure:    "agent_pinned_exit",
			PinnedAgent: "claude",
		},
	})

	// Node one runs the provider/1 plugin; Node two has NO provider plugin installed!
	one, two, oneNodes, _ := newNodeFixtures(t, func(a *App) {
		a.Secrets = t.TempDir()
		withBridges(t)(a)
		c := a.agent("gate").(*caller)
		a.gens.register(Offered{ID: "claude", Name: "Claude", Agent: dialectOnlyAgent{caller: c, dialects: []string{lMessages}}}, "")
		a.gens.register(Offered{ID: "codex", Name: "Codex", Agent: dialectOnlyAgent{caller: c, dialects: []string{lResponses}}}, "")
	})
	one.app.ProviderPlugin = &ProviderPluginConfig{ID: "egress-plug", Socket: fp.sock}
	one.app.turns.Go(func() { one.app.runProviderPlane(one.ctx) })
	// Node two has NO ProviderPlugin, only peer Nodes; its loopback proxy tunnels over Keywire E2E.
	two.app.turns.Go(func() { two.app.runProviderPlane(two.ctx) })

	// Wait until Node one has loaded its local catalog and Node two has pulled the sanitized directory.
	one.eventually("node one plugin active", func() bool { return one.app.providerPluginServes("p-net") })
	two.app.pullAllProviderPluginCatalogs(two.ctx)

	rawDir, err := providerDirectoryLister{two.app}.Query(context.Background(), keywire.Peer{Role: keywire.RoleMember}, nil)
	if err != nil {
		t.Fatalf("provider.directory on node two: %v", err)
	}
	var dir apppb.ProviderDirectory
	if err := proto.Unmarshal(rawDir, &dir); err != nil {
		t.Fatal(err)
	}
	byID := map[string]*apppb.RemoteProviderEntry{}
	for _, e := range dir.GetProviders() {
		byID[e.GetId()] = e
	}

	// 1. LOCAL_ONLY is withheld from peer Nodes.
	if _, leaked := byID["p-local"]; leaked {
		t.Fatal("p-local leaked to remote Node directory")
	}

	// 2. NETWORK_VIA_EXIT is visible AND usable on Node two via reached() -> Keywire E2E tunnel (zero secrets on Node two!).
	netEntry := byID["p-net"]
	if netEntry == nil || !netEntry.GetOnline() || !netEntry.GetAvailableHere() || netEntry.GetEgressNode() != oneNodes.self.String() {
		t.Fatalf("unexpected p-net entry on node two: %+v", netEntry)
	}
	remoteRow := &apppb.Provider{
		Id:       "p-net",
		Name:     "Pinned Egress Pool",
		Kind:     apppb.ProviderKind_PROVIDER_KIND_ENDPOINT,
		Node:     oneNodes.self.String(),
		Dialects: []string{lMessages},
	}
	if d, ok := two.app.dialectFor("claude", remoteRow); !ok || d != lMessages {
		t.Fatalf("dialectFor(claude, remote p-net) = (%q, %v), want (%q, true)", d, ok, lMessages)
	}
	remoteProv, err := two.app.reached(remoteRow, lMessages)
	if err != nil {
		t.Fatalf("reached(remote p-net): %v", err)
	}
	proxyTok, err := os.ReadFile(remoteProv.SecretFile)
	if err != nil {
		t.Fatalf("read remote proxy token: %v", err)
	}
	req, _ := http.NewRequest(http.MethodPost, remoteProv.BaseURL+"/v1/messages", strings.NewReader(`{"model":"pool-opus"}`))
	req.Header.Set("X-Api-Key", string(proxyTok))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("tunneled POST p-net: %v", err)
	}
	body, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	if res.StatusCode != http.StatusOK || !strings.Contains(string(body), `"via":"uds-tunnel"`) || !strings.Contains(string(body), `/v1/proxy/p-net/v1/messages`) {
		t.Fatalf("unexpected tunneled response: status=%d body=%s", res.StatusCode, body)
	}

	// 3. RESTRICTED is visible on Node two, marked unavailable, and refused on direct Keywire provider.proxy.
	restEntry := byID["p-restricted"]
	if restEntry == nil || restEntry.GetAvailableHere() || restEntry.GetUnavailableReason() != "restricted" {
		t.Fatalf("unexpected p-restricted entry: %+v", restEntry)
	}
	if _, err := two.app.RemotePinnedReached(oneNodes.self.String(), "p-restricted", lChat); err == nil {
		t.Fatal("RemotePinnedReached succeeded for restricted provider")
	}
	cl, err := two.app.Nodes.Client(two.ctx, oneNodes.self)
	if err != nil {
		t.Fatalf("node client to one: %v", err)
	}
	openRestricted, _ := proto.Marshal(&apppb.ProviderProxyOpen{ProviderId: "p-restricted", Method: http.MethodPost, Path: "/v1/chat/completions"})
	if ch, err := cl.OpenChannel(two.ctx, providerProxyChannel, openRestricted); err == nil {
		_, err = ch.Recv(two.ctx)
		_ = ch.Close()
		var fail *state.Failure
		if !errors.As(err, &fail) || fail.Code != "forbidden" {
			t.Fatalf("restricted provider.proxy expected forbidden, got %v", err)
		}
	} else {
		var fail *state.Failure
		if !errors.As(err, &fail) || fail.Code != "forbidden" {
			t.Fatalf("restricted provider.proxy open expected forbidden, got %v", err)
		}
	}

	// 4. AGENT_PINNED_EXIT is visible with pinned_agent="claude", and direct raw HTTP proxy is REFUSED
	// so both Claude and the model remain co-pinned to Node one via bridge.turn!
	pinnedEntry := byID["p-claude-pinned"]
	if pinnedEntry == nil || pinnedEntry.GetExposure() != apppb.ProviderExposure_PROVIDER_EXPOSURE_AGENT_PINNED_EXIT || pinnedEntry.GetPinnedAgent() != "claude" {
		t.Fatalf("unexpected p-claude-pinned entry: %+v", pinnedEntry)
	}
	if _, err := two.app.RemotePinnedReached(oneNodes.self.String(), "p-claude-pinned", lMessages); err == nil {
		t.Fatal("RemotePinnedReached allowed raw HTTP proxy for agent_pinned_exit provider")
	}
	openPinned, _ := proto.Marshal(&apppb.ProviderProxyOpen{ProviderId: "p-claude-pinned", Method: http.MethodPost, Path: "/v1/messages"})
	if ch, err := cl.OpenChannel(two.ctx, providerProxyChannel, openPinned); err == nil {
		_, err = ch.Recv(two.ctx)
		_ = ch.Close()
		var fail *state.Failure
		if !errors.As(err, &fail) || fail.Code != "forbidden" {
			t.Fatalf("agent_pinned_exit provider.proxy expected forbidden, got %v", err)
		}
	} else {
		var fail *state.Failure
		if !errors.As(err, &fail) || fail.Code != "forbidden" {
			t.Fatalf("agent_pinned_exit provider.proxy open expected forbidden, got %v", err)
		}
	}
}

func TestProviderPluginPerProviderTokenIsolationAndReconcile(t *testing.T) {
	fp := startFakeProviderPlugin(t, "plug-a", "inst-a", "helper-tok-a", nil)
	f := newFixtureWith(t, func(g *gate) Agent { return &caller{gate: g} }, func(a *App) {
		a.Secrets = t.TempDir()
		a.ProviderPlugin = &ProviderPluginConfig{ID: "plug-a", Socket: fp.sock}
		c := a.agent("gate").(*caller)
		a.gens.register(Offered{ID: "claude", Name: "Claude", Agent: dialectOnlyAgent{caller: c, dialects: []string{lMessages}}}, "")
		a.gens.register(Offered{ID: "codex", Name: "Codex", Agent: dialectOnlyAgent{caller: c, dialects: []string{lResponses}}}, "")
	})

	idA := pid
	idB := "sessionbbbbbbbbbbbbbbbbbba"
	f.must("provider.save", &apppb.SaveProvider{
		Id:       idA,
		Name:     "Vendor A",
		Kind:     apppb.ProviderKind_PROVIDER_KIND_ENDPOINT,
		Target:   manualTarget("https://a.example/v1", apppb.BaseMode_BASE_MODE_ROOT),
		Dialects: []string{lChat},
		Secret:   "sk-test-a-0000000000000000",
		Models:   map[string]*apppb.ModelIds{lChat: {Ids: []string{"m-a"}}},
	})
	f.must("provider.save", &apppb.SaveProvider{
		Id:       idB,
		Name:     "Vendor B",
		Kind:     apppb.ProviderKind_PROVIDER_KIND_ENDPOINT,
		Target:   manualTarget("https://b.example/v1", apppb.BaseMode_BASE_MODE_ROOT),
		Dialects: []string{lChat},
		Secret:   "sk-test-b-0000000000000000",
		Models:   map[string]*apppb.ModelIds{lChat: {Ids: []string{"m-b"}}},
	})
	f.eventually("both providers reconciled post-commit", func() bool {
		return f.app.providerPluginServes(idA) && f.app.providerPluginServes(idB) && len(fp.getSynced()) == 2
	})

	rowA := f.providerRow()
	var rowB *apppb.Provider
	_ = f.app.eachEntity(f.ctx, providers, func(b []byte) {
		p := &apppb.Provider{}
		if proto.Unmarshal(b, p) == nil && p.GetId() == idB {
			rowB = p
		}
	})

	reachedA, err := f.app.reached(rowA, lMessages)
	if err != nil {
		t.Fatalf("reached(A): %v", err)
	}
	reachedB, err := f.app.reached(rowB, lResponses)
	if err != nil {
		t.Fatalf("reached(B): %v", err)
	}
	tokA, err := os.ReadFile(reachedA.SecretFile)
	if err != nil {
		t.Fatal(err)
	}
	tokB, err := os.ReadFile(reachedB.SecretFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(tokA) == string(tokB) {
		t.Fatal("provider A and provider B shared the same proxy token")
	}

	// Token A works on provider A...
	reqA, _ := http.NewRequest(http.MethodPost, reachedA.BaseURL+"/v1/messages", strings.NewReader(`{}`))
	reqA.Header.Set("X-Api-Key", string(tokA))
	resA, err := http.DefaultClient.Do(reqA)
	if err != nil {
		t.Fatal(err)
	}
	_ = resA.Body.Close()
	if resA.StatusCode != http.StatusOK {
		t.Fatalf("token A on provider A = %d, want 200", resA.StatusCode)
	}

	// ...and is REJECTED (401) when presented to provider B!
	reqCross, _ := http.NewRequest(http.MethodPost, reachedB.BaseURL+"/responses", strings.NewReader(`{}`))
	reqCross.Header.Set("Authorization", "Bearer "+string(tokA))
	resCross, err := http.DefaultClient.Do(reqCross)
	if err != nil {
		t.Fatal(err)
	}
	_ = resCross.Body.Close()
	if resCross.StatusCode != http.StatusUnauthorized {
		t.Fatalf("cross-provider token reuse status = %d, want 401", resCross.StatusCode)
	}

	// Presets merged into provider.catalog + model listing via plugin.
	if !f.app.listEndpoint(context.Background(), rowA) {
		t.Fatal("listEndpoint via plugin failed")
	}
	rawCat, err := providerCatalogLister{f.app}.Query(context.Background(), keywire.Peer{Role: keywire.RoleOwner}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var cat apppb.ProviderCatalog
	if err := proto.Unmarshal(rawCat, &cat); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(cat.GetProviders(), func(cp *apppb.CatalogProvider) bool {
		return cp.GetId() == "synthetic-coding-plan"
	}) {
		t.Fatal("provider.catalog missing plugin preset")
	}
}

func TestProviderPluginFailsClosedAndDetectsRestart(t *testing.T) {
	fp := startFakeProviderPlugin(t, "plug-r", "inst-1", "tok-1", nil)
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) {
		a.Secrets = t.TempDir()
		a.ProviderPlugin = &ProviderPluginConfig{ID: "plug-r", Socket: fp.sock}
		a.providerPluginPollInterval = 40 * time.Millisecond
	})
	f.must("provider.save", &apppb.SaveProvider{
		Id:       pid,
		Name:     "Vendor",
		Kind:     apppb.ProviderKind_PROVIDER_KIND_ENDPOINT,
		Target:   manualTarget("https://vendor.example/v1", apppb.BaseMode_BASE_MODE_ROOT),
		Dialects: []string{lChat},
		Secret:   "sk-test-2222222222222222",
	})
	f.eventually("initial reconcile", func() bool { return f.app.providerPluginServes(pid) && len(fp.getSynced()) == 1 })

	row := f.providerRow()
	reached, err := f.app.reached(row, lChat)
	if err != nil {
		t.Fatal(err)
	}
	proxyTok, err := os.ReadFile(reached.SecretFile)
	if err != nil {
		t.Fatal(err)
	}

	// Simulate plugin restart with new instanceId + token; Node must reconnect & reconcile.
	fp.rotate("inst-2", "tok-2")
	f.eventually("reconciled into restarted plugin", func() bool {
		return f.app.providerPluginServes(pid) && len(fp.getSynced()) == 1
	})
	req, _ := http.NewRequest(http.MethodPost, reached.BaseURL+"/chat/completions", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+string(proxyTok))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("after restart status = %d, want 200", res.StatusCode)
	}
	fp.mu.Lock()
	gotAuth := fp.lastProxyAuth
	fp.mu.Unlock()
	if gotAuth != "Bearer tok-2" {
		t.Fatalf("restarted plugin saw auth %q, want Bearer tok-2", gotAuth)
	}

	// Disconnect plugin -> reached MUST fail closed (never expose raw vendor key).
	_ = fp.srv.Close()
	_ = os.Remove(fp.sock)
	f.eventually("cleared on disconnect", func() bool { return !f.app.providerPluginServes(pid) })
	if got, err := f.app.reached(row, lChat); err == nil {
		t.Fatalf("reached succeeded while plugin unavailable: %+v", got)
	}
}

func TestProviderPluginChildEnvExcludesCredentials(t *testing.T) {
	hostEnv := map[string]string{
		"PATH":                  "/usr/bin",
		"HTTPS_PROXY":           "http://127.0.0.1:7890",
		"HTTP_PROXY":            "http://user:pass@127.0.0.1:7890",
		"ANTHROPIC_API_KEY":     "sk-ant-secret",
		"OPENAI_API_KEY":        "sk-openai-secret",
		"GITHUB_TOKEN":          "ghp_secret",
		"AWS_SECRET_ACCESS_KEY": "aws-secret",
	}
	dataDir := t.TempDir()
	sock := filepath.Join(dataDir, "p.sock")
	env := providerPluginChildEnv(func(k string) (string, bool) {
		v, ok := hostEnv[k]
		return v, ok
	}, "example", sock, dataDir)

	got := map[string]string{}
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if ok {
			got[k] = v
		}
	}
	for _, forbidden := range []string{"HTTP_PROXY", "ANTHROPIC_API_KEY", "OPENAI_API_KEY", "GITHUB_TOKEN", "AWS_SECRET_ACCESS_KEY"} {
		if _, leaked := got[forbidden]; leaked {
			t.Fatalf("credential %s leaked into plugin child env", forbidden)
		}
	}
	if got["VANDRA_PLUGIN_PROTOCOL"] != providerPluginProtocol || got["VANDRA_PLUGIN_ID"] != "example" ||
		got["VANDRA_PLUGIN_SOCKET"] != sock || got["VANDRA_PLUGIN_DATA_DIR"] != dataDir {
		t.Fatalf("missing VANDRA_PLUGIN_* vars: %+v", got)
	}
	if got["PATH"] != "/usr/bin" || got["HTTPS_PROXY"] != "http://127.0.0.1:7890" {
		t.Fatalf("allowlisted non-secret vars missing: %+v", got)
	}
}

func TestValidateProviderProxyAddr(t *testing.T) {
	for _, bad := range []string{"", "0.0.0.0:3425", "[::]:3425", ":3425", "127.0.0.1:65536", "127.0.0.1:-1", "192.0.2.5:3425", "example.com:3425"} {
		if err := ValidateProviderProxyAddr(bad); err == nil {
			t.Errorf("ValidateProviderProxyAddr(%q) succeeded, want error", bad)
		}
	}
	for _, good := range []string{"127.0.0.1:0", "127.0.0.1:3425", "[::1]:3425", "localhost:3425"} {
		if err := ValidateProviderProxyAddr(good); err != nil {
			t.Errorf("ValidateProviderProxyAddr(%q) failed: %v", good, err)
		}
	}
}
