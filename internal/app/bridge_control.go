package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// BridgeInfo is a bridge this Node's agents can use.
type BridgeInfo struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Node           string `json:"node"`
	Engine         string `json:"engine"`
	EngineProvider string `json:"engine_provider,omitempty"`
}

// ProviderInfo is a provider of this Node, without its secret.
type ProviderInfo struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Kind         string   `json:"kind"`
	Local        bool     `json:"local,omitempty"`
	Agent        string   `json:"agent,omitempty"`
	Email        string   `json:"email,omitempty"`
	AccountLabel string   `json:"account_label,omitempty"`
	AccountState string   `json:"account_state,omitempty"`
	Catalog      string   `json:"catalog,omitempty"`
	BaseURL      string   `json:"base_url,omitempty"`
	Dialects     []string `json:"dialects,omitempty"`
	Models       []string `json:"models,omitempty"`
	UpdatedMs    int64    `json:"updated_ms,omitempty"`
	KeyVersion   string   `json:"key_version,omitempty"`
}

// NewProvider is what "providers add" takes: an endpoint, a catalogued
// provider by its catalog id or a relay by its base URL, or a Claude
// account, with its key or token.
type NewProvider struct {
	Name    string `json:"name"`
	Account bool   `json:"account,omitempty"`
	Catalog string `json:"catalog,omitempty"`
	Site    string `json:"site,omitempty"`
	Region  string `json:"region,omitempty"`
	BaseURL string `json:"base_url,omitempty"`
	// Mode is how BaseURL is read: "checked", the default, "corrected",
	// "exact" or "root".
	Mode string `json:"mode,omitempty"`
	// Bases are, by dialect, the bases of dialects served elsewhere, read
	// as typed.
	Bases    map[string]string `json:"bases,omitempty"`
	Dialects []string          `json:"dialects,omitempty"`
	Models   []string          `json:"models,omitempty"`
	Secret   string            `json:"secret"`
	// NoKey is a relay's or local server's that takes no key.
	NoKey bool `json:"no_key,omitempty"`
}

// Control answers a command of the Node's own user about bridges,
// providers, relays and Exits:
//   - "bridges";
//   - "bridges add <node> <agent> [<provider id>]", <node> a Node's name or
//     the start of its id, the provider one of that Node's;
//   - "providers";
//   - "providers add <NewProvider as JSON>";
//   - "relays", "relays add <url>", "relays remove <url>";
//   - "exits", "exits add <NewExit as JSON>", "exits remove <id prefix>".
func (a *App) Control(ctx context.Context, request string) (string, error) {
	f := strings.Fields(request)
	switch {
	case len(f) == 1 && f[0] == "bridges":
		return asJSON(a.bridgesInfo(ctx))
	case f[0] == "bridges" && (len(f) == 4 || len(f) == 5) && f[1] == "add":
		provider := ""
		if len(f) == 5 {
			provider = f[4]
		}
		return a.addBridge(ctx, f[2], f[3], provider)
	case f[0] == "relays":
		return a.relaysControl(f)
	case f[0] == "exits":
		return a.exitsControl(ctx, request)
	case len(f) == 1 && f[0] == "providers":
		return asJSON(a.providersInfo(ctx))
	case strings.HasPrefix(request, "providers pools "):
		return a.poolControl(ctx, strings.TrimPrefix(request, "providers pools "))
	case f[0] == "providers" && len(f) >= 3 && f[1] == "add":
		var m NewProvider
		if err := json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(request), "providers add"))), &m); err != nil {
			return "", errors.New("providers add takes a provider as JSON")
		}
		return a.addProvider(ctx, m)
	}
	return "", errors.New("unknown request")
}

func asJSON[T any](v T, err error) (string, error) {
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(v)
	return string(b), err
}

func (a *App) bridgesInfo(ctx context.Context) ([]BridgeInfo, error) {
	list := []BridgeInfo{}
	err := a.eachEntity(ctx, providers, func(b []byte) {
		p := &apppb.Provider{}
		if proto.Unmarshal(b, p) == nil && p.GetKind() == apppb.ProviderKind_PROVIDER_KIND_BRIDGE {
			list = append(list, BridgeInfo{ID: p.GetId(), Name: p.GetName(), Node: p.GetNode(), Engine: p.GetEngine(), EngineProvider: p.GetEngineProvider()})
		}
	})
	return list, err
}

func (a *App) providersInfo(ctx context.Context) ([]ProviderInfo, error) {
	list := []ProviderInfo{}
	err := a.eachEntity(ctx, providers, func(b []byte) {
		p := &apppb.Provider{}
		if proto.Unmarshal(b, p) == nil {
			kind := strings.ToLower(strings.TrimPrefix(p.GetKind().String(), "PROVIDER_KIND_"))
			var models []string
			if p.GetKind() == apppb.ProviderKind_PROVIDER_KIND_AGENT_ACCOUNT {
				for _, m := range p.GetAccountModels() {
					models = append(models, m.GetId())
				}
			} else {
				for _, ids := range p.GetModels() {
					models = append(models, ids.GetIds()...)
				}
			}
			accountState := ""
			if st := p.GetState(); st != apppb.AgentState_AGENT_STATE_UNSPECIFIED {
				accountState = strings.ToLower(strings.TrimPrefix(st.String(), "AGENT_STATE_"))
			}
			list = append(list, ProviderInfo{
				ID:           p.GetId(),
				Name:         p.GetName(),
				Kind:         kind,
				Local:        p.GetLocal(),
				Agent:        p.GetAgent(),
				Email:        p.GetAccount().GetEmail(),
				AccountLabel: p.GetAccount().GetLabel(),
				AccountState: accountState,
				Catalog:      p.GetTarget().GetCatalog().GetProvider(),
				BaseURL:      p.GetTarget().GetManual().GetBaseUrl(),
				Dialects:     p.GetDialects(),
				Models:       slices.Compact(slices.Sorted(slices.Values(models))),
				UpdatedMs:    p.GetUpdatedMs(),
				KeyVersion:   p.GetKeyVersion(),
			})
		}
	})
	return list, err
}

func (a *App) addProvider(ctx context.Context, n NewProvider) (string, error) {
	m := &apppb.SaveProvider{Id: uri.NewID().String(), Name: n.Name, Kind: apppb.ProviderKind_PROVIDER_KIND_ACCOUNT, Secret: n.Secret, NoKey: n.NoKey}
	if !n.Account {
		m.Kind, m.Dialects = apppb.ProviderKind_PROVIDER_KIND_ENDPOINT, n.Dialects
		if n.BaseURL != "" {
			mode, ok := apppb.BaseMode_value["BASE_MODE_"+strings.ToUpper(cmp.Or(n.Mode, "checked"))]
			if !ok {
				return "", errors.New("unknown base URL mode " + n.Mode)
			}
			manual := &apppb.ManualTarget{BaseUrl: n.BaseURL, Mode: apppb.BaseMode(mode)}
			for d, url := range n.Bases {
				if manual.Bases == nil {
					manual.Bases = map[string]*apppb.DialectBase{}
				}
				manual.Bases[d] = &apppb.DialectBase{BaseUrl: url, Mode: apppb.BaseMode_BASE_MODE_CHECKED}
			}
			m.Target = &apppb.ProviderTarget{Target: &apppb.ProviderTarget_Manual{Manual: manual}}
		} else {
			m.Target = &apppb.ProviderTarget{Target: &apppb.ProviderTarget_Catalog{Catalog: &apppb.CatalogTarget{Provider: n.Catalog, Site: n.Site, Region: n.Region}}}
		}
		// The models given are offered through each dialect given.
		if len(n.Models) > 0 {
			m.Models = map[string]*apppb.ModelIds{}
			for _, d := range n.Dialects {
				m.Models[d] = &apppb.ModelIds{Ids: n.Models}
			}
		}
	}
	if err := a.srv.Update(ctx, func(tx state.Tx) error { return a.saveProvider(tx, m) }); err != nil {
		return "", err
	}
	return m.GetId(), nil
}

// addBridge is the id of the bridge to agent on node, with that Node's
// provider if given, kept or made.
func (a *App) addBridge(ctx context.Context, node, agent, provider string) (string, error) {
	if a.Nodes == nil {
		return "", errors.New("this Node knows no other Nodes")
	}
	_, self := a.Nodes.Self()
	id := ""
	if node == "self" || strings.HasPrefix(self.String(), node) {
		id = self.String()
	}
	for _, o := range a.Nodes.Others() {
		if o.Name == node || strings.HasPrefix(o.ID.String(), node) {
			if id != "" {
				return "", errors.New("more than one Node is " + node)
			}
			id = o.ID.String()
		}
	}
	if id == "" {
		return "", errors.New("no Node " + node)
	}
	return a.openBridge(ctx, &apppb.OpenBridge{Node: id, Engine: agent, EngineProvider: provider})
}
