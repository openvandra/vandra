package app

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"net/http"
	"net/http/httputil"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	providerAdminUIQuery       = "provider.adminUI"
	providerAdminUIPrefix      = "/_provider-plugin-ui/"
	providerAdminUIEnterPath   = "/_provider-plugin-ui/_enter"
	providerAdminUICookieName  = "vandra_provider_ui"
	providerAdminUITicketTTL   = 2 * time.Minute
	providerAdminUISessionTTL  = 8 * time.Hour
	maxProviderAdminUITickets  = 64
	maxProviderAdminUISessions = 64
	pluginMirroredURLPrefix    = "http://provider-plugin.vandra.invalid/"
)

type providerAdminUIAuth struct {
	mu       sync.Mutex
	tickets  map[string]time.Time
	sessions map[string]time.Time
}

func (u *providerAdminUIAuth) mintTicket() (string, error) {
	tok, err := randomHexToken(32)
	if err != nil {
		return "", err
	}
	now := time.Now()
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.tickets == nil {
		u.tickets = map[string]time.Time{}
	}
	for k, exp := range u.tickets {
		if now.After(exp) {
			delete(u.tickets, k)
		}
	}
	for len(u.tickets) >= maxProviderAdminUITickets {
		for k := range u.tickets {
			delete(u.tickets, k)
			break
		}
	}
	u.tickets[tok] = now.Add(providerAdminUITicketTTL)
	return tok, nil
}

func (u *providerAdminUIAuth) redeemTicket(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", false
	}
	now := time.Now()
	u.mu.Lock()
	defer u.mu.Unlock()
	var matched string
	for k, exp := range u.tickets {
		if now.After(exp) {
			delete(u.tickets, k)
			continue
		}
		if subtle.ConstantTimeCompare([]byte(k), []byte(raw)) == 1 {
			matched = k
		}
	}
	if matched == "" {
		return "", false
	}
	delete(u.tickets, matched)

	sess, err := randomHexToken(32)
	if err != nil {
		return "", false
	}
	if u.sessions == nil {
		u.sessions = map[string]time.Time{}
	}
	for k, exp := range u.sessions {
		if now.After(exp) {
			delete(u.sessions, k)
		}
	}
	for len(u.sessions) >= maxProviderAdminUISessions {
		for k := range u.sessions {
			delete(u.sessions, k)
			break
		}
	}
	u.sessions[sess] = now.Add(providerAdminUISessionTTL)
	return sess, true
}

func (u *providerAdminUIAuth) validSession(raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return false
	}
	now := time.Now()
	u.mu.Lock()
	defer u.mu.Unlock()
	found := false
	for k, exp := range u.sessions {
		if now.After(exp) {
			delete(u.sessions, k)
			continue
		}
		if subtle.ConstantTimeCompare([]byte(k), []byte(raw)) == 1 {
			found = true
		}
	}
	return found
}

func (u *providerAdminUIAuth) clear() {
	u.mu.Lock()
	u.tickets = nil
	u.sessions = nil
	u.mu.Unlock()
}

type providerAdminUIQuerier struct{ a *App }

func (q providerAdminUIQuerier) Query(_ context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	if proto.Unmarshal(args, &apppb.GetProviderAdminUI{}) != nil {
		return nil, invalid("malformed provider.adminUI query")
	}
	q.a.providerPlugin.mu.RLock()
	active := q.a.providerPlugin.active && q.a.providerPlugin.capabilities["admin_ui"]
	pluginID := q.a.providerPlugin.pluginID
	pluginName := q.a.providerPlugin.pluginName
	var caps []string
	for c := range q.a.providerPlugin.capabilities {
		caps = append(caps, c)
	}
	q.a.providerPlugin.mu.RUnlock()
	slices.Sort(caps)

	if !active {
		return proto.Marshal(&apppb.ProviderAdminUI{Available: false})
	}
	ticket, err := q.a.providerAdminUI.mintTicket()
	if err != nil {
		return nil, err
	}
	return proto.Marshal(&apppb.ProviderAdminUI{
		Available:    true,
		PluginId:     pluginID,
		PluginName:   pluginName,
		EntryPath:    providerAdminUIEnterPath + "?ticket=" + url.QueryEscape(ticket),
		Capabilities: caps,
	})
}

// ProviderPluginUIHandler serves the active provider/1 plugin's native web
// configuration UI at /_provider-plugin-ui/ behind a one-time device-minted
// ticket and HttpOnly SameSite=Strict session cookie, forwarding strictly over
// the peer-UID-verified 0600 Unix domain socket.
func (a *App) ProviderPluginUIHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		w.Header().Set("Content-Security-Policy", "frame-ancestors 'self'")

		if !strings.HasPrefix(r.URL.Path, providerAdminUIPrefix) {
			http.NotFound(w, r)
			return
		}

		if r.URL.Path == providerAdminUIEnterPath {
			sess, ok := a.providerAdminUI.redeemTicket(r.URL.Query().Get("ticket"))
			if !ok {
				http.Error(w, "invalid or expired provider UI ticket", http.StatusUnauthorized)
				return
			}
			http.SetCookie(w, &http.Cookie{
				Name:     providerAdminUICookieName,
				Value:    sess,
				Path:     providerAdminUIPrefix,
				HttpOnly: true,
				SameSite: http.SameSiteStrictMode,
				Secure:   r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https"),
				MaxAge:   int(providerAdminUISessionTTL.Seconds()),
			})
			http.Redirect(w, r, providerAdminUIPrefix, http.StatusSeeOther)
			return
		}

		cookie, err := r.Cookie(providerAdminUICookieName)
		if err != nil || !a.providerAdminUI.validSession(cookie.Value) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}

		a.providerPlugin.mu.RLock()
		active := a.providerPlugin.active && a.providerPlugin.capabilities["admin_ui"]
		sock := a.providerPlugin.sock
		helperToken := a.providerPlugin.helperToken
		transport := a.providerPlugin.uiTransport
		a.providerPlugin.mu.RUnlock()
		if !active || sock == "" || transport == nil {
			http.Error(w, "provider plugin UI unavailable", http.StatusServiceUnavailable)
			return
		}

		rp := &httputil.ReverseProxy{
			Transport:     transport,
			FlushInterval: -1,
			Rewrite: func(pr *httputil.ProxyRequest) {
				tail := strings.TrimPrefix(pr.In.URL.Path, strings.TrimSuffix(providerAdminUIPrefix, "/"))
				if tail == "" {
					tail = "/"
				}
				pr.Out.URL.Scheme = "http"
				pr.Out.URL.Host = "vandra"
				pr.Out.Host = "vandra"
				pr.Out.URL.Path = "/v1/ui" + tail
				pr.Out.URL.RawPath = ""
				pr.Out.Header.Del("Cookie")
				pr.Out.Header.Del("Authorization")
				if helperToken != "" {
					pr.Out.Header.Set("Authorization", "Bearer "+helperToken)
				}
			},
			ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
				http.Error(w, "provider plugin UI unavailable", http.StatusBadGateway)
			},
		}
		rp.ServeHTTP(w, r)

		// Trigger an immediate catalog refresh whenever the user mutates
		// providers/accounts inside the plugin UI so Vandra's model picker
		// reflects changes right away.
		switch r.Method {
		case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
			signal(a.providerCatalogRefresh)
		}
	})
}

var lowercaseBase32 = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)

// pluginMirroredRowID maps a plugin-native provider ID to a deterministic,
// valid 26-character lowercase RFC-4648 base32 Vandra provider ID.
func pluginMirroredRowID(pluginID, rawID string) string {
	sum := sha256.Sum256([]byte("vandra-plugin-provider\x00" + pluginID + "\x00" + rawID))
	return lowercaseBase32.EncodeToString(sum[:16])
}

func isPluginMirroredProvider(p *apppb.Provider) bool {
	return strings.HasPrefix(p.GetTarget().GetManual().GetBaseUrl(), pluginMirroredURLPrefix)
}

// syncMirroredPluginProviders mirrors providers/OAuth accounts created natively
// inside the plugin's UI into Vandra's local providers collection (with zero
// secrets stored in Vandra) so every Vandra agent and chat model picker can
// select them immediately.
func (a *App) syncMirroredPluginProviders(ctx context.Context) {
	a.providerPlugin.mu.Lock()
	if !a.providerPlugin.active {
		a.providerPlugin.mu.Unlock()
		return
	}
	pluginID := a.providerPlugin.pluginID
	synced := a.providerPlugin.synced
	want := map[string]*apppb.RemoteProviderEntry{}
	rowToRaw := map[string]string{}
	for rawID, entry := range a.providerPlugin.localCatalog {
		if synced[rawID] {
			continue
		}
		rowID := pluginMirroredRowID(pluginID, rawID)
		want[rowID] = proto.CloneOf(entry)
		rowToRaw[rowID] = rawID
	}
	a.providerPlugin.mirroredToRaw = rowToRaw
	a.providerPlugin.mu.Unlock()

	var existingIDs []string
	if err := a.eachEntity(ctx, providers, func(b []byte) {
		p := &apppb.Provider{}
		if proto.Unmarshal(b, p) == nil && isPluginMirroredProvider(p) {
			existingIDs = append(existingIDs, p.GetId())
		}
	}); err != nil {
		return
	}

	_ = a.srv.Update(ctx, func(tx state.Tx) error {
		existingByID := make(map[string]*apppb.Provider, len(existingIDs))
		for _, id := range existingIDs {
			p, err := loadProvider(tx, id)
			if isNotFound(err) {
				continue
			}
			if err != nil {
				return err
			}
			if !isPluginMirroredProvider(p) {
				continue
			}
			existingByID[id] = p
			if _, keep := want[id]; !keep {
				if err := tx.Delete(providers, id); err != nil {
					return err
				}
			}
		}

		now := time.Now().UnixMilli()
		for rowID, entry := range want {
			rawID := rowToRaw[rowID]
			dialects := slices.Clone(entry.GetDialects())
			if len(dialects) == 0 {
				dialects = slices.Clone(providerPluginDialects)
			}
			models := make(map[string]*apppb.ModelIds, len(dialects))
			listed := make(map[string]*apppb.ModelIds, len(dialects))
			modelIDs := slices.Clone(entry.GetModels())
			for _, d := range dialects {
				if len(modelIDs) > 0 {
					models[d] = &apppb.ModelIds{Ids: modelIDs}
					listed[d] = &apppb.ModelIds{Ids: modelIDs}
				}
			}
			name := strings.TrimSpace(entry.GetName())
			if name == "" {
				name = rawID
			}
			row := &apppb.Provider{
				Id:   rowID,
				Name: name,
				Kind: apppb.ProviderKind_PROVIDER_KIND_ENDPOINT,
				Target: &apppb.ProviderTarget{
					Target: &apppb.ProviderTarget_Manual{
						Manual: &apppb.ManualTarget{
							BaseUrl: pluginMirroredURLPrefix + url.PathEscape(pluginID) + "/" + url.PathEscape(rawID),
							Mode:    apppb.BaseMode_BASE_MODE_ROOT,
						},
					},
				},
				Dialects:  dialects,
				Models:    models,
				Listed:    listed,
				ListedMs:  now,
				UpdatedMs: now,
				Local:     true,
				NoKey:     true,
			}
			if prev := existingByID[rowID]; prev != nil {
				row.UpdatedMs = prev.GetUpdatedMs()
				row.ListedMs = prev.GetListedMs()
				if proto.Equal(prev, row) {
					continue
				}
				row.UpdatedMs = max(now, prev.GetUpdatedMs()+1)
				row.ListedMs = now
			}
			a.setFamilies(row)
			b, err := proto.Marshal(row)
			if err != nil {
				return err
			}
			if err := tx.Put(providers, rowID, b); err != nil {
				return err
			}
		}
		return nil
	})
}
