package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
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
		capabilities: []string{"dialects", "presets", "models", "catalog", "proxy", "admin_ui"},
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
	mux.HandleFunc("/v1/ui/", func(w http.ResponseWriter, r *http.Request) {
		fp.mu.Lock()
		wantTok := fp.helperToken
		fp.mu.Unlock()
		if wantTok != "" && r.Header.Get("Authorization") != "Bearer "+wantTok {
			http.Error(w, "bad helper token", http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/v1/ui/" || r.URL.Path == "/v1/ui" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, "<!doctype html><title>Fake Plugin UI</title>")
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "ok")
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
	nodeIdx := 0
	one, two, oneNodes, _ := newNodeFixtures(t, func(a *App) {
		a.Secrets = t.TempDir()
		withBridges(t)(a)
		c := a.agent("gate").(*caller)
		a.gens.register(Offered{ID: "claude", Name: "Claude", Agent: dialectOnlyAgent{caller: c, dialects: []string{lMessages}}}, "")
		a.gens.register(Offered{ID: "codex", Name: "Codex", Agent: dialectOnlyAgent{caller: c, dialects: []string{lResponses}}}, "")
		if nodeIdx == 0 {
			a.ProviderPlugin = &ProviderPluginConfig{ID: "egress-plug", Socket: fp.sock}
		}
		nodeIdx++
	})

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

	// 1. LOCAL_ONLY is withheld from peer Nodes (both provider.pluginCatalog and provider.directory).
	if _, leaked := byID["p-local"]; leaked {
		t.Fatal("p-local leaked to remote Node directory")
	}
	rawPeerDir, err := providerDirectoryLister{one.app}.Query(context.Background(), keywire.Peer{Role: keywire.RoleOwner}, nil)
	if err != nil {
		t.Fatalf("provider.directory on node one as peer node: %v", err)
	}
	var peerDir apppb.ProviderDirectory
	if err := proto.Unmarshal(rawPeerDir, &peerDir); err != nil {
		t.Fatal(err)
	}
	for _, e := range peerDir.GetProviders() {
		if e.GetId() == "p-local" {
			t.Fatal("p-local leaked via provider.directory to remote peer Node")
		}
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

	// Simulate plugin restart with new instanceId + token; Node must reconnect,
	// revoke old local proxy token, and reconcile providers.
	fp.rotate("inst-2", "tok-2")
	f.eventually("reconciled into restarted plugin", func() bool {
		return f.app.providerPluginServes(pid) && len(fp.getSynced()) == 1
	})
	reqStale, _ := http.NewRequest(http.MethodPost, reached.BaseURL+"/chat/completions", strings.NewReader(`{}`))
	reqStale.Header.Set("Authorization", "Bearer "+string(proxyTok))
	resStale, err := http.DefaultClient.Do(reqStale)
	if err != nil {
		t.Fatal(err)
	}
	_ = resStale.Body.Close()
	if resStale.StatusCode != http.StatusUnauthorized {
		t.Fatalf("stale pre-restart token status = %d, want 401", resStale.StatusCode)
	}

	reachedAfter, err := f.app.reached(row, lChat)
	if err != nil {
		t.Fatal(err)
	}
	proxyTokAfter, err := os.ReadFile(reachedAfter.SecretFile)
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest(http.MethodPost, reachedAfter.BaseURL+"/chat/completions", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+string(proxyTokAfter))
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

func TestVerifyPrivateSocketPermissionsRejectsShared(t *testing.T) {
	dir, err := os.MkdirTemp("", "vp-perm-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "p.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	// 0600 socket in 0700 dir passes.
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(sock, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := verifyPrivateSocketPermissions(sock); err != nil {
		t.Fatalf("private socket rejected: %v", err)
	}

	// Permissive socket (0660) is rejected.
	if err := os.Chmod(sock, 0o660); err != nil {
		t.Fatal(err)
	}
	if err := verifyPrivateSocketPermissions(sock); err == nil {
		t.Fatal("expected permissive socket 0660 to be rejected")
	}

	// 0600 socket inside shared directory (0755) is rejected.
	if err := os.Chmod(sock, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := verifyPrivateSocketPermissions(sock); err == nil {
		t.Fatal("expected socket in shared 0755 directory to be rejected")
	}
}

func TestProviderPluginRealBinaryE2E(t *testing.T) {
	bin := strings.TrimSpace(os.Getenv("VANDRA_TEST_PROVIDER_PLUGIN_BIN"))
	if bin == "" {
		t.Skip("set VANDRA_TEST_PROVIDER_PLUGIN_BIN to run real plugin binary E2E")
	}

	// Fake upstream OpenAI-Chat-only vendor that Node one's real plugin will call.
	var (
		upstreamMu     sync.Mutex
		upstreamGotKey string
	)
	upstreamLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	upstreamMux := http.NewServeMux()
	upstreamMux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		upstreamMu.Lock()
		upstreamGotKey = r.Header.Get("Authorization")
		upstreamMu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":     "chatcmpl-e2e",
			"object": "chat.completion",
			"model":  "synth-chat",
			"choices": []map[string]any{
				{
					"index": 0,
					"message": map[string]any{
						"role":    "assistant",
						"content": "hello from real provider plugin via keywire",
					},
					"finish_reason": "stop",
				},
			},
			"usage": map[string]any{"prompt_tokens": 5, "completion_tokens": 7, "total_tokens": 12},
		})
	})
	upstreamSrv := &http.Server{Handler: upstreamMux}
	go func() { _ = upstreamSrv.Serve(upstreamLn) }()
	t.Cleanup(func() { _ = upstreamSrv.Close() })
	upstreamURL := "http://" + upstreamLn.Addr().String() + "/v1"

	sockDir, err := os.MkdirTemp("", "vp-e2e-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	sockPath := filepath.Join(sockDir, "plugin.sock")
	dataDir := filepath.Join(sockDir, "data")

	nodeIdx := 0
	one, two, oneNodes, _ := newNodeFixtures(t, func(a *App) {
		a.Secrets = t.TempDir()
		withBridges(t)(a)
		c := a.agent("gate").(*caller)
		a.gens.register(Offered{ID: "claude", Name: "Claude", Agent: dialectOnlyAgent{caller: c, dialects: []string{lMessages}}}, "")
		if nodeIdx == 0 {
			a.ProviderPlugin = &ProviderPluginConfig{
				ID:      "real-plugin",
				Argv:    []string{bin},
				Socket:  sockPath,
				DataDir: dataDir,
			}
		}
		nodeIdx++
	})

	// Save a provider on Node one; Node one reconciles it into the REAL vandra-magpie-plugin binary.
	const realKey = "sk-e2e-pinned-000000000000"
	one.must("provider.save", &apppb.SaveProvider{
		Id:       pid,
		Name:     "Real E2E Vendor",
		Kind:     apppb.ProviderKind_PROVIDER_KIND_ENDPOINT,
		Target:   manualTarget(upstreamURL, apppb.BaseMode_BASE_MODE_ROOT),
		Dialects: []string{lChat},
		Secret:   realKey,
		Local:    true,
		Models:   map[string]*apppb.ModelIds{lChat: {Ids: []string{"synth-chat"}}},
	})
	one.eventually("real plugin binary active and reconciled", func() bool {
		return one.app.providerPluginServes(pid)
	})

	// Set exposure to network_via_exit directly on the real plugin UDS and refresh Node one's catalog.
	udsClient := newVerifiedUnixHTTPClient(sockPath)
	reqExp, _ := http.NewRequest(http.MethodPut, "http://vandra/v1/exposure/"+pid, strings.NewReader(`{"exposure":"network_via_exit"}`))
	reqExp.Header.Set("Content-Type", "application/json")
	resExp, err := udsClient.Do(reqExp)
	if err != nil {
		t.Fatalf("PUT exposure: %v", err)
	}
	_ = resExp.Body.Close()
	if resExp.StatusCode != http.StatusOK {
		t.Fatalf("PUT exposure status = %d", resExp.StatusCode)
	}
	one.app.refreshLocalPluginCatalog(one.ctx, udsClient)
	two.eventually("node two proxy ready and remote catalog synced", func() bool {
		two.app.pullAllProviderPluginCatalogs(two.ctx)
		_, err := two.app.RemotePinnedReached(oneNodes.self.String(), pid, lMessages)
		return err == nil
	})

	// Node two (with NO plugin installed and NO upstream key!) sends an Anthropic Messages request
	// through Vandra's reached() -> Keywire E2E provider.proxy -> Node one -> real vandra-magpie-plugin
	// -> protocol translation (Anthropic Messages -> OpenAI Chat) -> fake upstream vendor!
	remoteRow := &apppb.Provider{
		Id:       pid,
		Name:     "Real E2E Vendor",
		Kind:     apppb.ProviderKind_PROVIDER_KIND_ENDPOINT,
		Node:     oneNodes.self.String(),
		Dialects: []string{lMessages},
	}
	reachedRemote, err := two.app.reached(remoteRow, lMessages)
	if err != nil {
		t.Fatalf("node two reached(remote): %v", err)
	}
	tok, err := os.ReadFile(reachedRemote.SecretFile)
	if err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(map[string]any{
		"model":      "synth-chat",
		"max_tokens": 32,
		"messages": []map[string]any{
			{
				"role":    "user",
				"content": "hi",
			},
		},
	})
	reqMsg, _ := http.NewRequest(http.MethodPost, reachedRemote.BaseURL+"/v1/messages", strings.NewReader(string(payload)))
	reqMsg.Header.Set("Content-Type", "application/json")
	reqMsg.Header.Set("Anthropic-Version", "2023-06-01")
	reqMsg.Header.Set("X-Api-Key", string(tok))
	resMsg, err := http.DefaultClient.Do(reqMsg)
	if err != nil {
		t.Fatalf("node two POST /v1/messages via real plugin: %v", err)
	}
	body, _ := io.ReadAll(resMsg.Body)
	_ = resMsg.Body.Close()
	if resMsg.StatusCode != http.StatusOK || !strings.Contains(string(body), "hello from real provider plugin via keywire") {
		t.Fatalf("real multi-node E2E reply status=%d body=%s", resMsg.StatusCode, body)
	}
	upstreamMu.Lock()
	gotKey := upstreamGotKey
	upstreamMu.Unlock()
	if gotKey != "Bearer "+realKey {
		t.Fatalf("upstream received auth %q, want Bearer %s", gotKey, realKey)
	}
}

func TestProviderPluginAdminUIAndMirroredProviders(t *testing.T) {
	fp := startFakeProviderPlugin(t, "synth", "inst-ui-1", "ui-secret-tok", []providerPluginCatalogEntry{
		{
			ID:       "native-oauth-claude",
			Name:     "Native OAuth Claude",
			Dialects: []string{lMessages, lChat},
			Models:   []string{"claude-sonnet-4-6"},
			Exposure: "local_only",
		},
	})
	nodeIdx := 0
	one, _, _, _ := newNodeFixtures(t, func(a *App) {
		a.Secrets = t.TempDir()
		if nodeIdx == 0 {
			a.ProviderPlugin = &ProviderPluginConfig{
				ID:        "synth",
				Socket:    fp.sock,
				ProxyAddr: "127.0.0.1:0",
			}
		}
		nodeIdx++
	})
	a := one.app
	ctx := one.ctx

	// Wait until the plugin connects and mirrors its native provider row.
	wantRowID := pluginMirroredRowID("synth", "native-oauth-claude")
	var mirrored *apppb.Provider
	one.eventually("mirrored plugin-native provider row", func() bool {
		if !a.providerPluginServes("native-oauth-claude") {
			return false
		}
		var found *apppb.Provider
		_ = a.eachEntity(ctx, providers, func(b []byte) {
			p := &apppb.Provider{}
			if proto.Unmarshal(b, p) == nil && p.GetId() == wantRowID {
				found = p
			}
		})
		if found != nil {
			mirrored = found
			return true
		}
		return false
	})
	if !mirrored.GetLocal() || !mirrored.GetNoKey() {
		t.Fatalf("mirrored row must be local and secret-free (local=%v noKey=%v)", mirrored.GetLocal(), mirrored.GetNoKey())
	}
	if !isPluginMirroredProvider(mirrored) {
		t.Fatalf("expected isPluginMirroredProvider=true for %v", mirrored.GetTarget())
	}

	// Reached endpoint for the mirrored row must route through the local UDS proxy
	// using the plugin's raw provider ID ("native-oauth-claude").
	reached, err := a.reached(mirrored, lMessages)
	if err != nil {
		t.Fatalf("reached(mirrored): %v", err)
	}
	if !strings.Contains(reached.BaseURL, "/vandra/p/local/native-oauth-claude") {
		t.Fatalf("reached mirrored BaseURL = %q, want raw plugin ID route", reached.BaseURL)
	}

	// provider.models query must route through providerPluginModels without upstream HTTP 404.
	lister := providerModelLister{a: a}
	reqBytes, err := proto.Marshal(&apppb.ListProviderModels{
		Id:       mirrored.GetId(),
		Target:   mirrored.GetTarget(),
		Dialects: []string{lMessages, lChat},
		NoKey:    true,
	})
	if err != nil {
		t.Fatal(err)
	}
	outBytes, err := lister.Query(ctx, keywire.Peer{}, reqBytes)
	if err != nil {
		t.Fatalf("provider.models via plugin: %v", err)
	}
	var listed apppb.ProviderModelList
	if err := proto.Unmarshal(outBytes, &listed); err != nil {
		t.Fatal(err)
	}
	if got := listed.GetListed()[lMessages].GetIds(); !slices.Contains(got, "synth-pro") {
		t.Fatalf("provider.models %s = %v, want synth-pro from plugin", lMessages, got)
	}
	if got := listed.GetListed()[lChat].GetIds(); !slices.Contains(got, "synth-fast") {
		t.Fatalf("provider.models %s = %v, want synth-fast from plugin", lChat, got)
	}

	// Admin UI handler security checks: unauthenticated request rejected with 401.
	uiHandler := a.ProviderPluginUIHandler()
	rec := httptest.NewRecorder()
	uiHandler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/_provider-plugin-ui/", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated UI request = %d, want 401", rec.Code)
	}

	// Mint one-time entry ticket via provider.adminUI query.
	querier := providerAdminUIQuerier{a: a}
	adminBytes, err := querier.Query(ctx, keywire.Peer{}, nil)
	if err != nil {
		t.Fatalf("provider.adminUI: %v", err)
	}
	var adminUI apppb.ProviderAdminUI
	if err := proto.Unmarshal(adminBytes, &adminUI); err != nil {
		t.Fatal(err)
	}
	if !adminUI.GetAvailable() || adminUI.GetPluginId() != "synth" || !strings.HasPrefix(adminUI.GetEntryPath(), "/_provider-plugin-ui/_enter?ticket=") {
		t.Fatalf("unexpected provider.adminUI response: %+v", &adminUI)
	}

	// Exchange one-time ticket -> sets HttpOnly; SameSite=Strict cookie & 303 redirect.
	enterRec := httptest.NewRecorder()
	uiHandler.ServeHTTP(enterRec, httptest.NewRequest(http.MethodGet, adminUI.GetEntryPath(), nil))
	if enterRec.Code != http.StatusSeeOther || enterRec.Header().Get("Location") != "/_provider-plugin-ui/" {
		t.Fatalf("_enter status=%d location=%q", enterRec.Code, enterRec.Header().Get("Location"))
	}
	cookies := enterRec.Result().Cookies()
	if len(cookies) == 0 || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteStrictMode {
		t.Fatalf("expected HttpOnly SameSite=Strict cookie, got %+v", cookies)
	}

	// Reusing the same ticket without the cookie must be rejected (401).
	reuseRec := httptest.NewRecorder()
	uiHandler.ServeHTTP(reuseRec, httptest.NewRequest(http.MethodGet, adminUI.GetEntryPath(), nil))
	if reuseRec.Code != http.StatusUnauthorized {
		t.Fatalf("reused ticket status=%d, want 401", reuseRec.Code)
	}

	// Authenticated request with session cookie proxies plugin UI with framing headers.
	pageReq := httptest.NewRequest(http.MethodGet, "/_provider-plugin-ui/", nil)
	pageReq.AddCookie(cookies[0])
	pageRec := httptest.NewRecorder()
	uiHandler.ServeHTTP(pageRec, pageReq)
	if pageRec.Code != http.StatusOK || !strings.Contains(pageRec.Body.String(), "<title>Fake Plugin UI</title>") {
		t.Fatalf("authenticated UI proxy status=%d body=%q", pageRec.Code, pageRec.Body.String())
	}
	if pageRec.Header().Get("X-Frame-Options") != "SAMEORIGIN" || !strings.Contains(pageRec.Header().Get("Content-Security-Policy"), "frame-ancestors 'self'") {
		t.Fatalf("missing framing protection headers: XFO=%q CSP=%q", pageRec.Header().Get("X-Frame-Options"), pageRec.Header().Get("Content-Security-Policy"))
	}
}
