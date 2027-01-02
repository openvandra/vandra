package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/plugin"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	providerPluginProtocol   = "provider/1"
	providerPluginMinBackoff = 200 * time.Millisecond
	providerPluginMaxBackoff = 30 * time.Second
	providerPluginPollEvery  = 15 * time.Second
	maxProviderPluginBody    = 8 << 20
	providerProxyPathPrefix  = "/vandra/p/"
	maxProviderProxyBody     = 64 << 20
)

// providerPluginDialects are the model API dialects translated by a provider/1
// plugin declaring the "dialects" capability.
var providerPluginDialects = []string{
	lMessages,
	lResponses,
	lChat,
}

// providerPluginAllowedEnv is the minimal non-secret host environment allowlist
// passed to an external provider/1 plugin process. Host agent credentials
// (ANTHROPIC_API_KEY, OPENAI_API_KEY, etc.) are never inherited.
var providerPluginAllowedEnv = []string{
	"PATH",
	"TMPDIR",
	"TZ",
	"LANG",
	"LC_ALL",
	"HTTP_PROXY",
	"HTTPS_PROXY",
	"NO_PROXY",
	"http_proxy",
	"https_proxy",
	"no_proxy",
	"SSL_CERT_FILE",
	"SSL_CERT_DIR",
}

func providerPluginUnavailable() error {
	return &state.Rejection{Code: "unavailable", Message: "provider plugin is unavailable"}
}

// ProviderPluginConfig configures the exclusive external provider/1 plugin on
// a Node. At most one provider plugin may be active on a Node.
type ProviderPluginConfig struct {
	// ID is the configured plugin instance ID.
	ID string
	// Argv is the command and arguments used to launch the plugin binary.
	Argv []string
	// Socket optionally overrides the 0600 Unix domain socket path.
	Socket string
	// DataDir optionally overrides the isolated 0700 plugin data directory.
	DataDir string
	// ProxyAddr optionally overrides the loopback listen host:port for
	// Vandra's in-process authenticated reverse proxy (defaults to 127.0.0.1:0).
	ProxyAddr string
}

type providerPluginState struct {
	mu            sync.RWMutex
	active        bool
	pluginID      string
	pluginName    string
	proxyURL      string
	helperToken   string
	capabilities  map[string]bool
	synced        map[string]bool
	localCatalog  map[string]*apppb.RemoteProviderEntry
	mirroredToRaw map[string]string
	presets       []providerPluginPresetSpec
	client        *http.Client
	uiTransport   *http.Transport
	sock          string

	// Per-provider scoped loopback proxy tokens: an agent granted provider A
	// cannot reuse its token to call provider B.
	tokens     map[string]string
	tokenFiles map[string]string

	// Sanitized catalogs pulled from peer egress Nodes, keyed by peer Node ID.
	remoteCatalogs map[string]*remoteNodeCatalog
}

type remoteNodeCatalog struct {
	nodeID    string
	pluginID  string
	updatedMs int64
	online    bool
	entries   map[string]*apppb.RemoteProviderEntry
}

type providerPluginInfo struct {
	Protocol     string   `json:"protocol"`
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	InstanceID   string   `json:"instanceId"`
	Ready        bool     `json:"ready"`
	Token        string   `json:"token,omitempty"`
	Capabilities []string `json:"capabilities"`
}

type providerPluginSpec struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Preset    string   `json:"preset,omitempty"`
	Key       string   `json:"key,omitempty"`
	NoKey     bool     `json:"noKey,omitempty"`
	Chat      string   `json:"chat,omitempty"`
	Responses string   `json:"responses,omitempty"`
	Anthropic string   `json:"anthropic,omitempty"`
	Models    []string `json:"models,omitempty"`
}

type providerPluginReconcileRequest struct {
	Providers []providerPluginSpec `json:"providers"`
}

type providerPluginReconcileResponse struct {
	Synced int      `json:"synced"`
	IDs    []string `json:"ids"`
}

type providerPluginCatalogEntry struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Dialects     []string `json:"dialects,omitempty"`
	Models       []string `json:"models,omitempty"`
	Exposure     string   `json:"exposure,omitempty"`
	AllowedNodes []string `json:"allowedNodes,omitempty"`
	PinnedAgent  string   `json:"pinnedAgent,omitempty"`
	Online       *bool    `json:"online,omitempty"`
	UpdatedMs    int64    `json:"updatedMs,omitempty"`
}

type providerPluginCatalogResponse struct {
	Providers []providerPluginCatalogEntry `json:"providers"`
	UpdatedMs int64                        `json:"updatedMs,omitempty"`
}

type providerPluginPresetRegion struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	Chat      string `json:"chat,omitempty"`
	Responses string `json:"responses,omitempty"`
	Anthropic string `json:"anthropic,omitempty"`
}

type providerPluginPresetSpec struct {
	ID        string                       `json:"id"`
	Name      string                       `json:"name"`
	Kind      string                       `json:"kind"`
	Chat      string                       `json:"chat,omitempty"`
	Responses string                       `json:"responses,omitempty"`
	Anthropic string                       `json:"anthropic,omitempty"`
	NoKey     bool                         `json:"noKey,omitempty"`
	Models    []string                     `json:"models,omitempty"`
	Regions   []providerPluginPresetRegion `json:"regions,omitempty"`
}

type providerPluginModelsResp struct {
	ProviderID string `json:"providerId"`
	Models     []struct {
		ID string `json:"id"`
	} `json:"models"`
}

// ValidateProviderProxyAddr ensures an explicit --provider-proxy-addr binds
// only a loopback host and a valid TCP port (0..65535).
func ValidateProviderProxyAddr(raw string) error {
	host, portStr, err := net.SplitHostPort(strings.TrimSpace(raw))
	if err != nil || portStr == "" {
		return fmt.Errorf("provider proxy address %q must be loopback host:port", raw)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 0 || port > 65535 {
		return fmt.Errorf("provider proxy address %q has invalid port %q", raw, portStr)
	}
	if host != "localhost" {
		ip := net.ParseIP(host)
		if ip == nil || !ip.IsLoopback() {
			return fmt.Errorf("provider proxy address %q must be loopback (127.0.0.1, ::1, or localhost)", raw)
		}
	}
	return nil
}

func (a *App) providerPluginConfigured() bool {
	return !a.Witness && a.ProviderPlugin != nil &&
		(len(a.ProviderPlugin.Argv) > 0 || strings.TrimSpace(a.ProviderPlugin.Socket) != "")
}

func (a *App) providerPluginServes(providerID string) bool {
	a.providerPlugin.mu.RLock()
	defer a.providerPlugin.mu.RUnlock()
	if !a.providerPlugin.active || a.providerPlugin.proxyURL == "" || !a.providerPlugin.capabilities["proxy"] {
		return false
	}
	if a.providerPlugin.synced[providerID] {
		return true
	}
	rawID := providerID
	if mapped, ok := a.providerPlugin.mirroredToRaw[providerID]; ok {
		rawID = mapped
	}
	entry, ok := a.providerPlugin.localCatalog[rawID]
	return ok && entry.GetOnline()
}

func (a *App) providerPluginRawID(providerID string) string {
	a.providerPlugin.mu.RLock()
	defer a.providerPlugin.mu.RUnlock()
	if mapped, ok := a.providerPlugin.mirroredToRaw[providerID]; ok {
		return mapped
	}
	return providerID
}

func (a *App) providerPluginDialectsFor(providerID string) []string {
	a.providerPlugin.mu.RLock()
	defer a.providerPlugin.mu.RUnlock()
	if !a.providerPlugin.active {
		return nil
	}
	if a.providerPlugin.capabilities["dialects"] {
		return providerPluginDialects
	}
	rawID := providerID
	if mapped, ok := a.providerPlugin.mirroredToRaw[providerID]; ok {
		rawID = mapped
	}
	if entry, ok := a.providerPlugin.localCatalog[rawID]; ok && len(entry.GetDialects()) > 0 {
		return slices.Clone(entry.GetDialects())
	}
	return nil
}

// providerPluginReached returns p routed through this Node's authenticated
// loopback proxy when served by the local provider/1 plugin. Agents receive
// only a per-provider scoped ephemeral loopback token file, never the raw
// upstream vendor API key or another provider's token.
func (a *App) providerPluginReached(p *apppb.Provider, d string) (*Provider, error) {
	if p.GetKind() != apppb.ProviderKind_PROVIDER_KIND_ENDPOINT {
		return nil, nil
	}
	if !a.providerPluginServes(p.GetId()) {
		return nil, providerPluginUnavailable()
	}
	rawID := a.providerPluginRawID(p.GetId())
	a.providerPlugin.mu.RLock()
	baseURL := a.providerPlugin.proxyURL
	a.providerPlugin.mu.RUnlock()
	if baseURL == "" {
		return nil, providerPluginUnavailable()
	}
	_, tokenFile, err := a.ensureProviderProxyToken("local", rawID)
	if err != nil {
		return nil, providerPluginUnavailable()
	}

	base := baseURL + providerProxyPathPrefix + "local/" + url.PathEscape(rawID)
	if d == lResponses || d == lChat {
		base += "/v1"
	}
	models := modelsFor(p, d)
	if len(models) == 0 {
		for _, other := range p.GetDialects() {
			if m := modelsFor(p, other); len(m) > 0 {
				models = m
				break
			}
		}
	}
	return &Provider{
		ID:              p.GetId(),
		Name:            p.GetName(),
		Kind:            p.GetKind(),
		Dialect:         d,
		BaseURL:         base,
		SecretFile:      tokenFile,
		Models:          models,
		CatalogProvider: p.GetTarget().GetCatalog().GetProvider(),
	}, nil
}

// providerPluginModels fetches live, catalog-enriched unprefixed model IDs for
// providerID when the active provider/1 plugin declares the "models" capability.
func (a *App) providerPluginModels(ctx context.Context, providerID string, refresh bool) ([]string, bool) {
	rawID := a.providerPluginRawID(providerID)
	a.providerPlugin.mu.RLock()
	active := a.providerPlugin.active && a.providerPlugin.capabilities["models"] &&
		(a.providerPlugin.synced[providerID] || a.providerPlugin.localCatalog[rawID] != nil)
	client := a.providerPlugin.client
	a.providerPlugin.mu.RUnlock()
	if !active || client == nil {
		return nil, false
	}
	endpoint := "http://vandra/v1/providers/" + url.PathEscape(rawID) + "/models"
	if refresh {
		endpoint += "?refresh=1"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, false
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, false
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return nil, false
	}
	var payload providerPluginModelsResp
	if err := json.NewDecoder(io.LimitReader(res.Body, maxProviderPluginBody)).Decode(&payload); err != nil {
		return nil, false
	}
	ids := make([]string, 0, min(len(payload.Models), maxListedModels))
	for _, m := range payload.Models {
		if id := strings.TrimSpace(m.ID); id != "" {
			ids = append(ids, id)
			if len(ids) >= maxListedModels {
				break
			}
		}
	}
	return ids, true
}

// mergeProviderPluginPresets augments Vandra's ProviderCatalog with additional
// vendor presets exposed by an active provider/1 plugin declaring "presets".
func (a *App) mergeProviderPluginPresets(out *apppb.ProviderCatalog, wanted []string) {
	a.providerPlugin.mu.RLock()
	presets := slices.Clone(a.providerPlugin.presets)
	translates := a.providerPlugin.active && a.providerPlugin.capabilities["dialects"]
	a.providerPlugin.mu.RUnlock()
	if len(presets) == 0 {
		return
	}
	existing := make(map[string]bool, len(out.GetProviders()))
	for _, p := range out.GetProviders() {
		existing[p.GetId()] = true
	}
	allowDialect := func(d string) bool {
		return translates || len(wanted) == 0 || slices.Contains(wanted, d)
	}
	for _, preset := range presets {
		if existing[preset.ID] || preset.NoKey {
			continue
		}
		var sites []*apppb.CatalogSite
		addSite := func(key, chat, responses, anthropic string) {
			var eps []*apppb.CatalogEndpoint
			if anthropic != "" && allowDialect(lMessages) {
				eps = append(eps, &apppb.CatalogEndpoint{Key: "anthropic", BaseUrl: anthropic, Dialects: []string{lMessages}})
			}
			if responses != "" && allowDialect(lResponses) {
				eps = append(eps, &apppb.CatalogEndpoint{Key: "responses", BaseUrl: responses, Dialects: []string{lResponses}})
			}
			if chat != "" && allowDialect(lChat) {
				eps = append(eps, &apppb.CatalogEndpoint{Key: "chat", BaseUrl: chat, Dialects: []string{lChat}})
			}
			if len(eps) > 0 {
				sites = append(sites, &apppb.CatalogSite{Key: key, Endpoints: eps})
			}
		}
		if len(preset.Regions) > 0 {
			for _, r := range preset.Regions {
				addSite(r.ID, r.Chat, r.Responses, r.Anthropic)
			}
		} else {
			addSite("default", preset.Chat, preset.Responses, preset.Anthropic)
		}
		if len(sites) == 0 {
			continue
		}
		out.Providers = append(out.Providers, &apppb.CatalogProvider{
			Id:    preset.ID,
			Name:  preset.Name,
			Sites: sites,
		})
		existing[preset.ID] = true
	}
}

func (a *App) runProviderPlane(ctx context.Context) {
	if a.Witness || a.Secrets == "" {
		return
	}
	hasLocal := a.providerPluginConfigured()
	hasPeers := a.Nodes != nil
	if !hasLocal && !hasPeers {
		return
	}
	defer a.clearProviderPluginAll()

	listenAddr := "127.0.0.1:0"
	if hasLocal && strings.TrimSpace(a.ProviderPlugin.ProxyAddr) != "" {
		listenAddr = strings.TrimSpace(a.ProviderPlugin.ProxyAddr)
	}
	if err := ValidateProviderProxyAddr(listenAddr); err != nil {
		slog.Warn("provider proxy disabled: invalid proxy address", "addr", listenAddr, "err", err)
		return
	}

	var cfg ProviderPluginConfig
	if hasLocal {
		cfg = *a.ProviderPlugin
		if cfg.ID == "" {
			cfg.ID = "provider"
		}
		if _, err := plugin.PlanLocal(cfg.ID, plugin.DriverProvider, nil); err != nil {
			slog.Warn("provider plugin disabled: invalid plugin id", "id", cfg.ID, "err", err)
			return
		}
		baseDir := filepath.Dir(a.Secrets)
		if strings.TrimSpace(cfg.Socket) == "" {
			cfg.Socket = filepath.Join(baseDir, "plugins", "provider", cfg.ID+".sock")
		}
		if strings.TrimSpace(cfg.DataDir) == "" {
			cfg.DataDir = filepath.Join(baseDir, "plugins", "provider", cfg.ID)
		}
	}

	// Vandra's Node owns the loopback proxy listener for its lifetime. It
	// authenticates every agent request with a per-provider scoped token and
	// routes local providers strictly over the peer-UID-verified 0600 UDS, or
	// remote pinned-egress providers over Keywire E2E (provider.proxy).
	stopProxy, err := a.startProviderLoopbackProxy(ctx, listenAddr, cfg.Socket)
	if err != nil {
		slog.Warn("provider loopback proxy failed to start", "addr", listenAddr, "err", err)
		return
	}
	defer stopProxy()

	if hasPeers {
		a.turns.Go(func() { a.providerDirectorySyncLoop(ctx) })
	}

	if !hasLocal {
		<-ctx.Done()
		return
	}

	if len(cfg.Argv) > 0 {
		a.turns.Go(func() { a.superviseProviderPlugin(ctx, cfg) })
	}
	// Establish the initial providers collection watch synchronously BEFORE
	// reconciliation starts; if the watch fails or closes later, retry with
	// backoff and signal reconcile after reconnecting.
	initialSub, _ := a.srv.Watch(ctx, providers, nil)
	a.turns.Go(func() { a.watchProvidersForPluginLoop(ctx, initialSub) })

	a.manageProviderPluginLoop(ctx, cfg)
}

func (a *App) watchProvidersForPluginLoop(ctx context.Context, sub *state.Subscription) {
	backoff := providerPluginMinBackoff
	for ctx.Err() == nil {
		if sub == nil {
			var err error
			sub, err = a.srv.Watch(ctx, providers, nil)
			if err != nil {
				if !sleepCtx(ctx, backoff) {
					return
				}
				backoff = min(backoff*2, providerPluginMaxBackoff)
				continue
			}
			backoff = providerPluginMinBackoff
			signal(a.providerPluginSync)
		}
		for {
			if _, err := sub.Next(ctx); err != nil {
				_ = sub.Close()
				sub = nil
				break
			}
			signal(a.providerPluginSync)
		}
		if ctx.Err() != nil {
			return
		}
		if !sleepCtx(ctx, backoff) {
			return
		}
		backoff = min(backoff*2, providerPluginMaxBackoff)
	}
	if sub != nil {
		_ = sub.Close()
	}
}

func (a *App) startProviderLoopbackProxy(ctx context.Context, listenAddr, localSock string) (func(), error) {
	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return nil, err
	}
	proxyURL := "http://" + loopbackHostPort(ln.Addr().String())

	var localTransport *http.Transport
	var localRP *httputil.ReverseProxy
	if strings.TrimSpace(localSock) != "" {
		localTransport = newVerifiedUnixTransport(localSock)
		localRP = &httputil.ReverseProxy{
			Transport:     localTransport,
			FlushInterval: -1,
			Rewrite: func(pr *httputil.ProxyRequest) {
				// Incoming path is /vandra/p/local/{providerID}/{tail...}.
				rest := strings.TrimPrefix(pr.In.URL.Path, providerProxyPathPrefix+"local/")
				pr.Out.URL.Scheme = "http"
				pr.Out.URL.Host = "vandra"
				pr.Out.Host = "vandra"
				pr.Out.URL.Path = "/v1/proxy/" + rest
				pr.Out.URL.RawPath = ""
				pr.Out.Header.Del("Authorization")
				pr.Out.Header.Del("X-Api-Key")
				pr.Out.Header.Del("X-Goog-Api-Key")
				a.providerPlugin.mu.RLock()
				helperToken := a.providerPlugin.helperToken
				a.providerPlugin.mu.RUnlock()
				if helperToken != "" {
					pr.Out.Header.Set("Authorization", "Bearer "+helperToken)
				}
			},
			ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
				http.Error(w, "provider plugin unavailable", http.StatusBadGateway)
			},
		}
	}

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, providerProxyPathPrefix) {
			http.NotFound(w, r)
			return
		}
		rest := strings.TrimPrefix(r.URL.Path, providerProxyPathPrefix)
		scope, afterScope, ok := strings.Cut(rest, "/")
		if !ok {
			http.NotFound(w, r)
			return
		}
		switch scope {
		case "local":
			// r.URL.Path is already decoded by net/http; never double-unescape.
			providerID, tail, ok := strings.Cut(afterScope, "/")
			if !ok || providerID == "" || strings.Contains(providerID, "/") || strings.Contains(providerID, "..") {
				http.NotFound(w, r)
				return
			}
			if !allowedProxyMethod(r.Method) || !allowedProxyPath("/"+tail) {
				http.Error(w, "method or path not allowed", http.StatusBadRequest)
				return
			}
			if !a.verifyProviderProxyToken(r, "local", providerID) {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			if localRP != nil && a.providerPluginServes(providerID) {
				localRP.ServeHTTP(w, r)
				return
			}
			http.Error(w, "provider unavailable", http.StatusServiceUnavailable)
		case "node":
			egressNodeID, afterNode, ok := strings.Cut(afterScope, "/")
			if !ok || egressNodeID == "" || strings.Contains(egressNodeID, "..") {
				http.NotFound(w, r)
				return
			}
			providerID, tail, ok := strings.Cut(afterNode, "/")
			if !ok || providerID == "" || strings.Contains(providerID, "/") || strings.Contains(providerID, "..") {
				http.NotFound(w, r)
				return
			}
			if !allowedProxyMethod(r.Method) || !allowedProxyPath("/"+tail) {
				http.Error(w, "method or path not allowed", http.StatusBadRequest)
				return
			}
			if !a.verifyProviderProxyToken(r, egressNodeID, providerID) {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			if entry, ok := a.remoteProxyTarget(egressNodeID, providerID); ok {
				a.tunnelProviderProxyHTTP(w, r, entry, "/"+tail)
				return
			}
			http.Error(w, "provider unavailable", http.StatusServiceUnavailable)
		default:
			http.NotFound(w, r)
		}
	})

	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 30 * time.Second,
	}

	a.providerPlugin.mu.Lock()
	a.providerPlugin.proxyURL = proxyURL
	a.providerPlugin.sock = localSock
	a.providerPlugin.uiTransport = localTransport
	a.providerPlugin.mu.Unlock()

	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Warn("provider loopback proxy stopped", "err", err)
		}
	}()
	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()

	var once sync.Once
	return func() {
		once.Do(func() {
			shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_ = srv.Shutdown(shutCtx)
			if localTransport != nil {
				localTransport.CloseIdleConnections()
			}
			a.removeAllProviderProxyTokens()
		})
	}, nil
}

func providerProxyTokenKey(egress, providerID string) string {
	return egress + "\x00" + providerID
}

func (a *App) ensureProviderProxyToken(egress, providerID string) (string, string, error) {
	if a.Secrets == "" {
		return "", "", errors.New("no secrets directory")
	}
	key := providerProxyTokenKey(egress, providerID)
	a.providerPlugin.mu.Lock()
	defer a.providerPlugin.mu.Unlock()
	if a.providerPlugin.tokens == nil {
		a.providerPlugin.tokens = map[string]string{}
		a.providerPlugin.tokenFiles = map[string]string{}
	}
	if tok, ok := a.providerPlugin.tokens[key]; ok {
		if path, ok2 := a.providerPlugin.tokenFiles[key]; ok2 {
			if _, err := os.Stat(path); err == nil {
				return tok, path, nil
			}
		}
	}
	tok, err := randomHexToken(32)
	if err != nil {
		return "", "", err
	}
	if err := os.MkdirAll(a.Secrets, 0o700); err != nil {
		return "", "", err
	}
	sum := sha256.Sum256([]byte(key))
	path := filepath.Join(a.Secrets, ".provider-proxy-"+hex.EncodeToString(sum[:12])+".token")
	if err := os.WriteFile(path, []byte(tok), 0o600); err != nil {
		return "", "", err
	}
	a.providerPlugin.tokens[key] = tok
	a.providerPlugin.tokenFiles[key] = path
	return tok, path, nil
}

func (a *App) verifyProviderProxyToken(r *http.Request, egress, providerID string) bool {
	a.providerPlugin.mu.RLock()
	want := a.providerPlugin.tokens[providerProxyTokenKey(egress, providerID)]
	a.providerPlugin.mu.RUnlock()
	if want == "" {
		return false
	}
	return validBearerOrAPIKey(r, want)
}

func (a *App) removeAllProviderProxyTokens() {
	a.providerPlugin.mu.Lock()
	files := a.providerPlugin.tokenFiles
	a.providerPlugin.tokens = nil
	a.providerPlugin.tokenFiles = nil
	a.providerPlugin.mu.Unlock()
	for _, p := range files {
		if p != "" {
			_ = os.Remove(p)
		}
	}
}

func isProxyEnvVar(key string) bool {
	switch strings.ToLower(key) {
	case "http_proxy", "https_proxy":
		return true
	default:
		return false
	}
}

// providerPluginChildEnv constructs a minimal, credential-free environment for
// an external provider/1 plugin process. Only explicitly allowlisted non-secret
// variables plus the four VANDRA_PLUGIN_* variables are passed; any proxy URL
// carrying embedded userinfo credentials is dropped.
func providerPluginChildEnv(lookup func(string) (string, bool), id, sock, dataDir string) []string {
	out := make([]string, 0, len(providerPluginAllowedEnv)+4)
	for _, key := range providerPluginAllowedEnv {
		v, ok := lookup(key)
		if !ok || v == "" {
			continue
		}
		if isProxyEnvVar(key) {
			u, err := url.Parse(v)
			if err != nil || u.User != nil {
				continue
			}
		}
		out = append(out, key+"="+v)
	}
	out = append(out,
		"VANDRA_PLUGIN_PROTOCOL="+providerPluginProtocol,
		"VANDRA_PLUGIN_ID="+id,
		"VANDRA_PLUGIN_SOCKET="+sock,
		"VANDRA_PLUGIN_DATA_DIR="+dataDir,
	)
	return out
}

func (a *App) superviseProviderPlugin(ctx context.Context, cfg ProviderPluginConfig) {
	backoff := time.Second
	for ctx.Err() == nil {
		if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
			slog.Warn("provider plugin data dir mkdir failed", "dir", cfg.DataDir, "err", err)
			if !sleepCtx(ctx, backoff) {
				return
			}
			backoff = min(backoff*2, providerPluginMaxBackoff)
			continue
		}
		if err := os.MkdirAll(filepath.Dir(cfg.Socket), 0o700); err != nil {
			slog.Warn("provider plugin socket dir mkdir failed", "sock", cfg.Socket, "err", err)
			if !sleepCtx(ctx, backoff) {
				return
			}
			backoff = min(backoff*2, providerPluginMaxBackoff)
			continue
		}
		cmd := exec.CommandContext(ctx, cfg.Argv[0], cfg.Argv[1:]...)
		cmd.Env = providerPluginChildEnv(os.LookupEnv, cfg.ID, cfg.Socket, cfg.DataDir)
		cmd.WaitDelay = 5 * time.Second
		cmd.Stdout = io.Discard
		cmd.Stderr = io.Discard
		started := time.Now()
		if err := cmd.Start(); err != nil {
			slog.Warn("provider plugin start failed", "id", cfg.ID, "err", err)
			if !sleepCtx(ctx, backoff) {
				return
			}
			backoff = min(backoff*2, providerPluginMaxBackoff)
			continue
		}
		err := cmd.Wait()
		signal(a.providerPluginReset)
		if ctx.Err() != nil {
			return
		}
		if time.Since(started) > 10*time.Second {
			backoff = time.Second
		}
		slog.Warn("provider plugin exited; restarting", "id", cfg.ID, "err", err, "backoff", backoff)
		if !sleepCtx(ctx, backoff) {
			return
		}
		backoff = min(backoff*2, providerPluginMaxBackoff)
	}
}

func (a *App) manageProviderPluginLoop(ctx context.Context, cfg ProviderPluginConfig) {
	client := newVerifiedUnixHTTPClient(cfg.Socket)
	defer client.CloseIdleConnections()

	backoff := providerPluginMinBackoff
	for ctx.Err() == nil {
		connected := a.runProviderPluginSession(ctx, cfg, client)
		a.clearProviderPluginSession()
		client.CloseIdleConnections()
		a.notifyPeersProviderPluginChanged(ctx)
		if ctx.Err() != nil {
			return
		}
		if connected {
			backoff = providerPluginMinBackoff
		}
		if !sleepCtx(ctx, backoff) {
			return
		}
		backoff = min(backoff*2, providerPluginMaxBackoff)
	}
}

func (a *App) runProviderPluginSession(ctx context.Context, cfg ProviderPluginConfig, client *http.Client) bool {
	select {
	case <-a.providerPluginReset:
	default:
	}

	plan, err := plugin.PlanLocal(cfg.ID, plugin.DriverProvider, nil)
	if err != nil {
		slog.Warn("provider plugin invalid local plan", "id", cfg.ID, "err", err)
		return false
	}

	info, err := fetchProviderPluginInfo(ctx, client)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			slog.Debug("provider plugin connect pending", "id", cfg.ID, "err", err)
		}
		return false
	}
	if info.Protocol != providerPluginProtocol || info.ID != cfg.ID || strings.TrimSpace(info.InstanceID) == "" {
		slog.Warn("provider plugin handshake mismatch", "want_id", cfg.ID, "got_id", info.ID, "protocol", info.Protocol)
		return false
	}
	usableCaps, err := plan.CheckHandshake(plugin.Handshake{
		ID:           info.ID,
		Name:         info.Name,
		Capabilities: info.Capabilities,
	})
	if err != nil {
		slog.Warn("provider plugin handshake refused", "id", cfg.ID, "err", err)
		return false
	}
	capMap := make(map[string]bool, len(usableCaps))
	for _, c := range usableCaps {
		capMap[c] = true
	}

	var presets []providerPluginPresetSpec
	if capMap["presets"] {
		if fetched, err := fetchProviderPluginPresets(ctx, client); err == nil {
			presets = fetched
		}
	}

	a.providerPlugin.mu.Lock()
	a.providerPlugin.active = true
	a.providerPlugin.pluginID = info.ID
	a.providerPlugin.pluginName = info.Name
	a.providerPlugin.helperToken = strings.TrimSpace(info.Token)
	a.providerPlugin.capabilities = capMap
	a.providerPlugin.presets = presets
	a.providerPlugin.client = client
	if a.providerPlugin.synced == nil {
		a.providerPlugin.synced = map[string]bool{}
	}
	a.providerPlugin.mu.Unlock()

	if err := a.reconcileProviderPlugin(ctx, client); err != nil {
		slog.Warn("initial provider plugin reconcile failed", "id", cfg.ID, "err", err)
		return false
	}
	if capMap["catalog"] {
		a.refreshLocalPluginCatalog(ctx, client)
		a.syncMirroredPluginProviders(ctx)
	}
	a.notifyPeersProviderPluginChanged(ctx)
	signal(a.providersListed)

	pollEvery := a.providerPluginPollInterval
	if pollEvery <= 0 {
		pollEvery = providerPluginPollEvery
	}
	tick := time.NewTicker(pollEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return true
		case <-a.providerPluginReset:
			slog.Debug("provider plugin helper exited; reconnecting", "id", cfg.ID)
			return true
		case <-a.providerCatalogRefresh:
			if capMap["catalog"] {
				if a.refreshLocalPluginCatalog(ctx, client) {
					a.syncMirroredPluginProviders(ctx)
					a.notifyPeersProviderPluginChanged(ctx)
				}
			}
		case <-a.providerPluginSync:
			if err := a.reconcileProviderPlugin(ctx, client); err != nil {
				slog.Warn("provider plugin reconcile failed; reconnecting", "id", cfg.ID, "err", err)
				return true
			}
			if capMap["catalog"] {
				a.refreshLocalPluginCatalog(ctx, client)
				a.syncMirroredPluginProviders(ctx)
			}
			a.notifyPeersProviderPluginChanged(ctx)
			signal(a.providersListed)
		case <-tick.C:
			next, err := fetchProviderPluginInfo(ctx, client)
			if err != nil {
				slog.Debug("provider plugin health check failed", "id", cfg.ID, "err", err)
				return true
			}
			if providerPluginInfoChanged(info, next) {
				slog.Info("provider plugin restarted; reconnecting and reconciling", "id", cfg.ID)
				return true
			}
			if capMap["catalog"] && a.refreshLocalPluginCatalog(ctx, client) {
				a.syncMirroredPluginProviders(ctx)
				a.notifyPeersProviderPluginChanged(ctx)
			}
		}
	}
}

func providerPluginInfoChanged(prev, next providerPluginInfo) bool {
	if prev.Protocol != next.Protocol || prev.ID != next.ID || prev.InstanceID != next.InstanceID ||
		strings.TrimSpace(prev.Token) != strings.TrimSpace(next.Token) {
		return true
	}
	a := slices.Clone(prev.Capabilities)
	b := slices.Clone(next.Capabilities)
	slices.Sort(a)
	slices.Sort(b)
	return !slices.Equal(a, b)
}

func (a *App) reconcileProviderPlugin(ctx context.Context, client *http.Client) error {
	var rows []*apppb.Provider
	if err := a.eachEntity(ctx, providers, func(b []byte) {
		p := &apppb.Provider{}
		if proto.Unmarshal(b, p) == nil && p.GetKind() == apppb.ProviderKind_PROVIDER_KIND_ENDPOINT && !isPluginMirroredProvider(p) {
			rows = append(rows, p)
		}
	}); err != nil {
		return err
	}

	specs := make([]providerPluginSpec, 0, len(rows))
	for _, p := range rows {
		spec, ok := a.buildProviderPluginSpec(p)
		if !ok {
			continue
		}
		specs = append(specs, spec)
	}

	body, err := json.Marshal(providerPluginReconcileRequest{Providers: specs})
	if err != nil {
		return err
	}
	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPut, "http://vandra/v1/providers", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("reconcile status %d", res.StatusCode)
	}
	var out providerPluginReconcileResponse
	if err := json.NewDecoder(io.LimitReader(res.Body, maxProviderPluginBody)).Decode(&out); err != nil {
		return err
	}

	synced := make(map[string]bool, len(out.IDs))
	for _, id := range out.IDs {
		synced[id] = true
	}
	a.providerPlugin.mu.Lock()
	a.providerPlugin.synced = synced
	stale := a.collectStaleLocalTokensLocked()
	a.providerPlugin.mu.Unlock()
	for _, p := range stale {
		_ = os.Remove(p)
	}
	return nil
}

func (a *App) collectStaleLocalTokensLocked() []string {
	var drop []string
	prefix := "local\x00"
	for key, path := range a.providerPlugin.tokenFiles {
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		id := strings.TrimPrefix(key, prefix)
		if !a.providerPlugin.synced[id] && a.providerPlugin.localCatalog[id] == nil {
			delete(a.providerPlugin.tokens, key)
			delete(a.providerPlugin.tokenFiles, key)
			if path != "" {
				drop = append(drop, path)
			}
		}
	}
	return drop
}

func (a *App) buildProviderPluginSpec(p *apppb.Provider) (providerPluginSpec, bool) {
	u, err := resolveTarget(p.GetTarget(), p.GetDialects())
	if err != nil {
		return providerPluginSpec{}, false
	}
	spec := providerPluginSpec{
		ID:     p.GetId(),
		Name:   p.GetName(),
		Preset: p.GetTarget().GetCatalog().GetProvider(),
		NoKey:  p.GetNoKey(),
	}
	if !p.GetNoKey() {
		raw, err := os.ReadFile(a.keyFile(p))
		if err != nil {
			return providerPluginSpec{}, false
		}
		spec.Key = strings.TrimSpace(string(raw))
	}
	for _, d := range p.GetDialects() {
		r, err := u.Dialect(d)
		if err != nil {
			continue
		}
		switch d {
		case lMessages:
			spec.Anthropic = r.BaseURL
		case lResponses:
			spec.Responses = r.BaseURL
		case lChat:
			spec.Chat = r.BaseURL
		}
	}
	if spec.Anthropic == "" && spec.Responses == "" && spec.Chat == "" {
		return providerPluginSpec{}, false
	}
	seen := map[string]bool{}
	for _, d := range p.GetDialects() {
		for _, id := range p.GetModels()[d].GetIds() {
			if id != "" && !seen[id] {
				seen[id] = true
				spec.Models = append(spec.Models, id)
			}
		}
	}
	return spec, true
}

func (a *App) refreshLocalPluginCatalog(ctx context.Context, client *http.Client) bool {
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, "http://vandra/v1/catalog", nil)
	if err != nil {
		return false
	}
	res, err := client.Do(req)
	if err != nil {
		return false
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return false
	}
	var payload providerPluginCatalogResponse
	if err := json.NewDecoder(io.LimitReader(res.Body, maxProviderPluginBody)).Decode(&payload); err != nil {
		return false
	}

	selfNode := a.selfID()
	a.providerPlugin.mu.Lock()
	pluginID := a.providerPlugin.pluginID
	translates := a.providerPlugin.capabilities["dialects"]
	next := make(map[string]*apppb.RemoteProviderEntry, len(payload.Providers))
	for _, raw := range payload.Providers {
		id := strings.TrimSpace(raw.ID)
		if id == "" || strings.Contains(id, "/") || strings.Contains(id, "..") {
			continue
		}
		online := true
		if raw.Online != nil {
			online = *raw.Online
		}
		dialects := slices.Clone(raw.Dialects)
		if len(dialects) == 0 && translates {
			dialects = slices.Clone(providerPluginDialects)
		}
		exp := parseProviderExposure(raw.Exposure)
		next[id] = &apppb.RemoteProviderEntry{
			Id:           id,
			Name:         strings.TrimSpace(raw.Name),
			EgressNode:   selfNode,
			PluginId:     pluginID,
			Dialects:     dialects,
			Models:       slices.Clone(raw.Models),
			Exposure:     exp,
			AllowedNodes: slices.Clone(raw.AllowedNodes),
			PinnedAgent:  strings.TrimSpace(raw.PinnedAgent),
			Online:       online,
			UpdatedMs:    raw.UpdatedMs,
		}
	}
	changed := !equalCatalogMaps(a.providerPlugin.localCatalog, next)
	a.providerPlugin.localCatalog = next
	a.providerPlugin.mu.Unlock()
	return changed
}

func parseProviderExposure(raw string) apppb.ProviderExposure {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "network_via_exit":
		return apppb.ProviderExposure_PROVIDER_EXPOSURE_NETWORK_VIA_EXIT
	case "restricted":
		return apppb.ProviderExposure_PROVIDER_EXPOSURE_RESTRICTED
	case "agent_pinned_exit":
		return apppb.ProviderExposure_PROVIDER_EXPOSURE_AGENT_PINNED_EXIT
	default:
		return apppb.ProviderExposure_PROVIDER_EXPOSURE_LOCAL_ONLY
	}
}

func equalCatalogMaps(a, b map[string]*apppb.RemoteProviderEntry) bool {
	if len(a) != len(b) {
		return false
	}
	for k, va := range a {
		vb, ok := b[k]
		if !ok || !proto.Equal(va, vb) {
			return false
		}
	}
	return true
}

func (a *App) clearProviderPluginSession() {
	a.providerPlugin.mu.Lock()
	a.providerPlugin.active = false
	a.providerPlugin.helperToken = ""
	a.providerPlugin.capabilities = nil
	a.providerPlugin.synced = nil
	a.providerPlugin.localCatalog = nil
	a.providerPlugin.presets = nil
	a.providerPlugin.client = nil
	stale := a.collectStaleLocalTokensLocked()
	a.providerPlugin.mu.Unlock()
	for _, p := range stale {
		_ = os.Remove(p)
	}
}

func (a *App) clearProviderPluginAll() {
	a.clearProviderPluginSession()
	a.providerAdminUI.clear()
	a.providerPlugin.mu.Lock()
	a.providerPlugin.proxyURL = ""
	a.providerPlugin.sock = ""
	a.providerPlugin.uiTransport = nil
	a.providerPlugin.mirroredToRaw = nil
	a.providerPlugin.remoteCatalogs = nil
	a.providerPlugin.mu.Unlock()
	a.removeAllProviderProxyTokens()
}

func verifyPrivateSocketPermissions(sock string) error {
	fi, err := os.Lstat(sock)
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSocket == 0 {
		return fmt.Errorf("provider plugin path %s is not a unix socket", sock)
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("refused permissive provider plugin socket %s (mode %04o)", sock, fi.Mode().Perm())
	}
	dirFi, err := os.Stat(filepath.Dir(sock))
	if err != nil {
		return err
	}
	if dirFi.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("refused provider plugin socket in shared directory %s (mode %04o)", filepath.Dir(sock), dirFi.Mode().Perm())
	}
	return nil
}

func newVerifiedUnixTransport(sock string) *http.Transport {
	return &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			if err := verifyPrivateSocketPermissions(sock); err != nil {
				return nil, err
			}
			conn, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "unix", sock)
			if err != nil {
				return nil, err
			}
			if err := verifyUnixConnPeerUID(conn); err != nil {
				_ = conn.Close()
				return nil, err
			}
			return conn, nil
		},
	}
}

func newVerifiedUnixHTTPClient(sock string) *http.Client {
	return &http.Client{Transport: newVerifiedUnixTransport(sock)}
}

func verifyUnixConnPeerUID(conn net.Conn) error {
	uc, ok := conn.(*net.UnixConn)
	if !ok {
		return errors.New("expected unix socket connection")
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return err
	}
	var (
		peerUID int
		credErr error
	)
	if err := raw.Control(func(fd uintptr) {
		peerUID, credErr = unixPeerUID(int(fd))
	}); err != nil {
		return err
	}
	if credErr != nil {
		return fmt.Errorf("verify unix socket peer uid: %w", credErr)
	}
	if peerUID != os.Geteuid() {
		return fmt.Errorf("refused unix socket owned by uid %d (want %d)", peerUID, os.Geteuid())
	}
	return nil
}

func validBearerOrAPIKey(r *http.Request, want string) bool {
	if want == "" {
		return false
	}
	if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
		got := strings.TrimPrefix(auth, "Bearer ")
		if subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1 {
			return true
		}
	}
	if key := r.Header.Get("X-Api-Key"); key != "" {
		if subtle.ConstantTimeCompare([]byte(key), []byte(want)) == 1 {
			return true
		}
	}
	return false
}

func randomHexToken(nBytes int) (string, error) {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func loopbackHostPort(addr string) string {
	h, p, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	if h == "" || h == "0.0.0.0" || h == "::" {
		return net.JoinHostPort("127.0.0.1", p)
	}
	return addr
}

func fetchProviderPluginInfo(ctx context.Context, client *http.Client) (providerPluginInfo, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, "http://vandra/v1/info", nil)
	if err != nil {
		return providerPluginInfo{}, err
	}
	res, err := client.Do(req)
	if err != nil {
		return providerPluginInfo{}, err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return providerPluginInfo{}, fmt.Errorf("provider plugin info status %d", res.StatusCode)
	}
	var info providerPluginInfo
	if err := json.NewDecoder(io.LimitReader(res.Body, maxProviderPluginBody)).Decode(&info); err != nil {
		return providerPluginInfo{}, err
	}
	if !info.Ready {
		return providerPluginInfo{}, errors.New("provider plugin not ready")
	}
	return info, nil
}

func fetchProviderPluginPresets(ctx context.Context, client *http.Client) ([]providerPluginPresetSpec, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, "http://vandra/v1/presets", nil)
	if err != nil {
		return nil, err
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("provider plugin presets status %d", res.StatusCode)
	}
	var payload struct {
		Presets []providerPluginPresetSpec `json:"presets"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, maxProviderPluginBody)).Decode(&payload); err != nil {
		return nil, err
	}
	return payload.Presets, nil
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
