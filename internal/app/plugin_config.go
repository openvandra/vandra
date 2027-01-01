package app

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/plugin"
	"github.com/openvandra/vandra/internal/app/internal/registrar"
	"github.com/openvandra/vandra/internal/apppb"
)

// Adapters translate the shipped declaration to the plugin's own store.
// A write and any dedicated command touching the same settings must call
// touchConfig in the transaction that saves them.
type configAdapter struct {
	schema *plugin.Config
	read   func(state.Tx, *apppb.Session) (configValues, error)
	write  func(state.Tx, configTarget, map[string]any) error
	reason func(*apppb.Session, string) string
	// Resolve inherited fields after computing the shared Node revision.
	inherit func(*apppb.Session, configValues) error
	// reference checks a provider, or a model under it, as this caller.
	reference func(state.Tx, configTarget, string, string) bool
}

type configValues struct {
	values  map[string]any
	secrets map[string]bool
}

type configTarget struct {
	peer    keywire.Peer
	token   *apppb.Token
	node    string
	scope   string
	session *apppb.Session
	narrow  bool
	reason  string
}

func (a *App) configTarget(ctx context.Context, tx state.Tx, peer keywire.Peer, scope, id string) (configTarget, error) {
	if scope == "" {
		scope = "node"
	}
	target := configTarget{peer: peer, scope: scope, node: a.selfID()}
	nodeScope := scope == "node" && id == ""
	sessionScope := scope == "session" && validID(id)
	if !nodeScope && !sessionScope {
		return target, invalid("expected node or session with a local session id")
	}
	if t, ok := tokenFrom(ctx, peer); ok {
		data, found, err := tx.Get(tokens, t.GetId())
		if err != nil {
			return target, err
		}
		live, valid := a.checkKeptToken(data)
		if !found || !valid || live.GetId() != t.GetId() || live.GetLevel() < apppb.TokenLevel_TOKEN_LEVEL_READ {
			return target, forbidden()
		}
		target.token = live
		target.narrow = !a.wholeNode(live.GetScope())
		if scope == "node" && target.narrow {
			return target, forbidden()
		}
		if scope == "node" && live.GetLevel() < apppb.TokenLevel_TOKEN_LEVEL_MANAGE {
			target.reason = "Managing this Node is required."
		} else if scope == "session" && live.GetLevel() < apppb.TokenLevel_TOKEN_LEVEL_CONTROL {
			target.reason = "Control of this session is required."
		}
	} else if !device(peer) || !a.pairedForGood(peer) {
		return target, forbidden()
	}
	if scope == "session" {
		s, err := loadSession(tx, id)
		if target.narrow && (err != nil || !a.scopeReaches(target.token.GetScope(), s)) {
			return target, forbidden()
		}
		if err != nil {
			return target, err
		}
		target.session = s
	}
	return target, nil
}

func (c configAdapter) view(target configTarget) *plugin.ConfigView {
	if c.schema == nil {
		return nil
	}
	if target.session != nil {
		return c.schema.Session
	}
	return c.schema.Node
}

func (c configAdapter) restriction(target configTarget, name string) string {
	if target.reason != "" {
		return target.reason
	}
	if c.view(target).Fields[name].Secret {
		return "This setting cannot be changed here yet."
	}
	if c.reason != nil {
		return c.reason(target.session, name)
	}
	return ""
}

func (c configAdapter) summary(target configTarget) *apppb.PluginConfigSummary {
	v := c.view(target)
	if v == nil {
		return nil
	}
	out := &apppb.PluginConfigSummary{Version: 1, Fields: uint32(len(v.Names)), SchemaRevision: c.schema.Revision}
	for _, name := range v.Names {
		out.Reason = c.restriction(target, name)
		if out.Reason == "" {
			out.Editable = true
			break
		}
	}
	return out
}

const configRevisions = "plugin-config-revisions"

func touchConfig(tx state.Tx, instance, id string) error {
	return tx.Put(configRevisions, instance+"/"+id, []byte(rand.Text()))
}

// Include the actual values as well as the write stamp so that edits
// made by an older binary while downgraded also invalidate open forms.
func configRevision(tx state.Tx, node, instance, id string, v configValues) (string, error) {
	key := instance + "/" + id
	stamp, _, err := tx.Get(configRevisions, key)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	enc := json.NewEncoder(h)
	if err := enc.Encode([]any{node, key, stamp, v.values, v.secrets}); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

type configSnapshot struct {
	local, parent            configValues
	revision, parentRevision string
}

func (c configAdapter) snapshot(tx state.Tx, instance string, target configTarget) (configSnapshot, error) {
	var x configSnapshot
	var err error
	x.local, err = c.read(tx, target.session)
	if err != nil {
		return x, err
	}
	x.revision, err = configRevision(tx, target.node, instance, target.session.GetId(), x.local)
	if err != nil || target.session == nil {
		return x, err
	}
	if c.schema.Node != nil {
		x.parent, err = c.read(tx, nil)
		if err != nil {
			return x, err
		}
	}
	x.parentRevision, err = configRevision(tx, target.node, instance, "", x.parent)
	if err == nil && c.inherit != nil {
		err = c.inherit(target.session, x.parent)
	}
	return x, err
}

func (x configSnapshot) resolve(v *plugin.ConfigView) (effective, restore map[string]any) {
	effective, restore = map[string]any{}, map[string]any{}
	for name, f := range v.Fields {
		if f.Secret {
			continue
		}
		value := f.Default
		if n, ok := x.parent.values[name]; ok {
			value = n
		}
		if value != nil {
			restore[name] = value
		}
		if n, ok := x.local.values[name]; ok {
			value = n
		}
		if value != nil {
			effective[name] = value
		}
	}
	return effective, restore
}

func configScalar(value any) []byte {
	if value == nil {
		return nil
	}
	b, _ := json.Marshal(value)
	return b
}

func (c configAdapter) detail(target configTarget, x configSnapshot) *apppb.PluginConfig {
	v := c.view(target)
	out := &apppb.PluginConfig{Scope: target.scope, SessionId: target.session.GetId(), SchemaJson: v.JSON, SchemaRevision: c.schema.Revision,
		Revision: x.revision, ParentRevision: x.parentRevision}
	effective, restore := x.resolve(v)
	for _, name := range v.Names {
		f := &apppb.PluginConfigField{Name: name, Reason: c.restriction(target, name), Visible: v.Visible(name, effective)}
		f.Editable = f.Reason == ""
		if v.Fields[name].Secret {
			set := x.local.secrets[name] || x.parent.secrets[name]
			f.SecretSet = &set
		} else {
			f.LocalJson = configScalar(x.local.values[name])
			f.RestoreJson = configScalar(restore[name])
			f.EffectiveJson = configScalar(effective[name])
			switch {
			case f.LocalJson != nil:
				f.Source = target.scope
			case x.parent.values[name] != nil:
				f.Source = "node"
			case f.EffectiveJson != nil:
				f.Source = "default"
			}
		}
		out.Fields = append(out.Fields, f)
	}
	return out
}

func (c configAdapter) validate(tx state.Tx, target configTarget, x configSnapshot, patch map[string]any) error {
	v := c.view(target)
	x.local.values = maps.Clone(x.local.values)
	if x.local.values == nil {
		x.local.values = map[string]any{}
	}
	for name, value := range patch {
		if c.restriction(target, name) != "" {
			return forbidden()
		}
		if value == nil {
			delete(x.local.values, name)
		} else {
			x.local.values[name] = value
		}
	}
	effective, _ := x.resolve(v)
	if len(configScalar(effective)) > plugin.MaxConfigBytes || len(configScalar(x.local.values)) > plugin.MaxConfigBytes {
		return invalid("plugin configuration too large")
	}
	for _, name := range v.Names {
		f := v.Fields[name]
		if f.Secret {
			continue
		}
		value, ok := effective[name]
		if f.Required && !ok || ok && !f.Accepts(value) {
			return invalid("invalid setting: " + name)
		}
		if _, changed := patch[name]; changed && !v.Visible(name, effective) {
			return invalid("hidden setting: " + name)
		}
		if !ok || f.UI.Control != "provider" && f.UI.Control != "model" {
			continue
		}
		provider, _ := value.(string)
		model := ""
		if f.UI.Control == "model" {
			model = provider
			provider, _ = effective[f.UI.Provider].(string)
		}
		if provider == "" || c.reference == nil || !c.reference(tx, target, provider, model) {
			return invalid("unavailable provider or model")
		}
	}
	return nil
}

// Read the row that commits the installation, without acquiring a
// registrar lock from inside State. Both registrars persist in this store.
func (p *plugins) configGeneration(tx state.Tx, id string) (string, error) {
	if p.grants.Authority != nil {
		gen, err := registrar.StoredGeneration(tx.Get, id)
		if err != nil {
			return "", pluginError(err)
		}
		if gen == "" {
			return "", pluginError(plugin.ErrStaleGeneration)
		}
		return gen, nil
	}
	key := registrar.InstancePrefix + id
	data, ok, err := tx.Get(pluginRegistrarName, rowID(key))
	if err != nil {
		return "", err
	}
	var e registrar.Entry
	var in plugin.Instance
	if !ok || json.Unmarshal(data, &e) != nil || e.Key != key || json.Unmarshal(e.Value, &in) != nil || in.ID != id || in.Removed {
		return "", pluginError(plugin.ErrStaleGeneration)
	}
	return in.Generation.String(), nil
}

func (a *App) configurePlugin(ctx context.Context, call state.Call) error {
	m, err := decodePlugin[apppb.ConfigurePlugin](call.Payload)
	if err != nil {
		return err
	}
	if m.Scope == "" || m.ExpectedRevision == "" || m.SchemaRevision == "" || m.Generation == "" ||
		(m.Scope == "session") != (m.ParentRevision != "") || len(m.ProtoReflect().GetUnknown()) != 0 {
		return invalid("expected a scope and the versions from plugin.info")
	}
	target, err := a.configTarget(ctx, call.Tx, call.Peer, m.Scope, m.SessionId)
	if err != nil {
		return err
	}
	if target.reason != "" {
		return forbidden()
	}
	p, err := a.pluginsLoaded()
	if err != nil {
		return err
	}
	c := p.config[m.Instance]
	v := c.view(target)
	if v == nil {
		return invalid("no settings at this scope")
	}
	generation, err := p.configGeneration(call.Tx, m.Instance)
	if err != nil {
		return err
	}
	x, err := c.snapshot(call.Tx, m.Instance, target)
	if err != nil {
		return err
	}
	out := &apppb.ConfiguredPlugin{Instance: m.Instance, Generation: generation, SessionId: m.SessionId, Revision: x.revision, ParentRevision: x.parentRevision}
	if m.Generation != out.Generation || m.SchemaRevision != c.schema.Revision || m.ExpectedRevision != x.revision || m.ParentRevision != x.parentRevision {
		out.Conflict = true
		out.Current = c.detail(target, x)
		return setCallResult(call, mustMarshal(out))
	}
	patch, err := v.Patch(m.Set, m.Unset)
	if errors.Is(err, plugin.ErrSecretNotEditable) {
		return invalid("this setting cannot be changed here yet")
	}
	if err != nil {
		return invalid("invalid plugin configuration patch")
	}
	if err := c.validate(call.Tx, target, x, patch); err != nil {
		return err
	}
	if err := c.write(call.Tx, target, patch); err != nil {
		return err
	}
	if target.session != nil {
		target.session, err = loadSession(call.Tx, m.SessionId)
		if err != nil {
			return err
		}
	}
	values, err := c.read(call.Tx, target.session)
	if err != nil {
		return err
	}
	out.Revision, err = configRevision(call.Tx, target.node, m.Instance, m.SessionId, values)
	if err != nil {
		return err
	}
	return setCallResult(call, mustMarshal(out))
}
