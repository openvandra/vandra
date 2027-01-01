package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/autocompact"
	"github.com/openvandra/vandra/internal/app/internal/plugin"
	"github.com/openvandra/vandra/internal/app/internal/registrar"
	"github.com/openvandra/vandra/internal/apppb"
)

// The Node's own, undeclared collections of plugin state: the control
// document as this Node's registrar holds it, and the revokes and
// disables it took or received.
const (
	pluginRegistrarName = "plugin-registrar"
	pluginLedgerName    = "plugin-ledger"
	pluginLocalLedger   = "plugin-local-ops"
	pluginHeldName      = "plugin-held"
	pluginPage          = 1024
)

// plugins are the Network's plugins as this Node knows them: the
// registrar it writes the control document through, and the grants.
type plugins struct {
	manifests map[string]*plugin.Manifest
	compact   *autocompact.Policy
	config    map[string]configAdapter
	local     *registrar.Local
	reg       registrar.Registrar
	grants    *plugin.Grants
	// held are the rows of what grants holds as last kept; only Keep,
	// serialized by the grants, touches them.
	held  map[string][]byte
	stats statsBook
}

// errNoPlugins is a plugin call before the Node has loaded them.
var errNoPlugins = &state.Rejection{Code: "unavailable", Message: "plugins are not loaded yet"}

func (a *App) pluginsLoaded() (*plugins, error) {
	p := a.plugins.Load()
	if p == nil {
		return nil, errNoPlugins
	}
	return p, nil
}

// alone reports whether this Node is the Network's only one: its
// registrar is fresh only then, until the consensus group stands.
func (a *App) alone() bool { return a.Nodes == nil || a.Nodes.Alone() }

func (a *App) bindPlugins(shipped map[string]*plugin.Manifest) (*plugins, error) {
	policy, err := autocompact.Bind(shipped)
	if err != nil {
		return nil, err
	}
	config := map[string]configAdapter{}
	if policy != nil {
		config[policy.Manifest.ID] = a.compactConfig(policy)
	}
	return &plugins{manifests: shipped, compact: policy, config: config}, nil
}

// loadPlugins reads what this Node kept of the control document and of
// its revokes, and adds the shipped plugins the document lacks.
func (a *App) loadPlugins(ctx context.Context) error {
	shipped, err := plugin.Shipped()
	if err != nil {
		return err
	}
	p, err := a.bindPlugins(shipped)
	if err != nil {
		return err
	}
	// What runs on this Node is recorded here, in a group too.
	local, err := a.loadLedger(ctx, nil, pluginLocalLedger)
	if err != nil {
		return err
	}
	if g := a.group.node.Load(); g != nil && g.Bound() {
		p.reg, p.local = g, local
		p.grants = &plugin.Grants{Registrar: g, Authority: g, Node: g.Origin()}
		a.plugins.Store(p)
		return nil
	}
	var entries []registrar.Entry
	if err := a.readRows(ctx, pluginRegistrarName, func(b []byte) error {
		var e registrar.Entry
		if err := json.Unmarshal(b, &e); err != nil {
			return err
		}
		entries = append(entries, e)
		return nil
	}); err != nil {
		return err
	}
	reg, err := a.loadLedger(ctx, entries, pluginLedgerName)
	if err != nil {
		return err
	}
	p.reg, p.local, p.held = reg, local, map[string][]byte{}
	var held plugin.Held
	if err := a.readRows(ctx, pluginHeldName, func(b []byte) error {
		var h plugin.Held
		if err := json.Unmarshal(b, &h); err != nil {
			return err
		}
		held.Revokes = append(held.Revokes, h.Revokes...)
		held.Disabled = append(held.Disabled, h.Disabled...)
		return nil
	}); err != nil {
		return err
	}
	p.grants = &plugin.Grants{Registrar: reg, Node: a.selfID(), Keep: func(h plugin.Held) error { return a.keepHeld(p, h) }}
	p.grants.Restore(held)
	for id, row := range heldRows(held) {
		p.held[id] = row
	}
	if err := p.grants.SeedShipped(ctx); err != nil {
		return err
	}
	a.plugins.Store(p)
	return nil
}

// readRows hands each live row of a collection of this Node's to each.
func (a *App) readRows(ctx context.Context, collection string, each func([]byte) error) error {
	var after uint64
	for {
		page, err := a.srv.Read(ctx, collection, after, pluginPage, 4<<20)
		if err != nil {
			return err
		}
		for _, r := range page.Rows {
			after = r.Version
			if r.Deleted {
				continue
			}
			if err := each(r.Data); err != nil {
				return err
			}
		}
		if !page.More || len(page.Rows) == 0 {
			return nil
		}
	}
}

// rowID names a row by a key that may be longer than a row id.
func rowID(key string) string {
	h := sha256.Sum256([]byte(key))
	return hex.EncodeToString(h[:])
}

// registrarStore keeps the local registrar's entries in the Node's state.
type registrarStore struct {
	a          *App
	collection string
}

func (a *App) loadLedger(ctx context.Context, entries []registrar.Entry, collection string) (*registrar.Local, error) {
	reg, err := registrar.NewLocalFrom(entries, registrarStore{a, collection}, a.alone)
	if err != nil {
		return nil, err
	}
	var rows [][]byte
	total := 0
	if err := a.readRows(ctx, collection, func(row []byte) error {
		total += len(row)
		if len(rows) >= 16385 || total > 4<<20+1024 {
			return registrar.ErrLedgerFull
		}
		rows = append(rows, row)
		return nil
	}); err != nil {
		return nil, err
	}
	return reg, reg.RestoreLedger(rows)
}

func (s registrarStore) Save(changed []registrar.Entry, rows map[string][]byte) error {
	return s.a.srv.Update(context.Background(), func(tx state.Tx) error {
		var grantOp *apppb.PluginGrantAudit
		for id, row := range rows {
			if row == nil {
				if err := tx.Delete(s.collection, id); err != nil {
					return err
				}
			} else if err := tx.Put(s.collection, id, row); err != nil {
				return err
			} else {
				event, err := operationEvent(row)
				if err != nil {
					return err
				}
				if event == nil {
					continue
				}
				if event.Plugin.Method == pluginGrantCommand && event.Plugin.Status == registrar.Done {
					grantOp = event.Plugin
				} else if err := s.a.auditEvent(tx, event); err != nil {
					return err
				}
			}
		}
		for _, e := range changed {
			if e.Value == nil {
				if err := tx.Delete(pluginRegistrarName, rowID(e.Key)); err != nil {
					return err
				}
				continue
			}
			b, err := json.Marshal(e)
			if err != nil {
				return err
			}
			if e.Key == routerDefaultKey {
				var v routerDefault
				if err := json.Unmarshal(e.Value, &v); err != nil {
					return err
				}
				if len(v.Shared) > 0 {
					d, err := decodePlugin[apppb.RouterSettings](v.Shared)
					if err != nil {
						return err
					}
					if _, err := takeRouterSettings(tx, d); err != nil {
						return err
					}
				}
			}
			if e.IsGrant() {
				var grant plugin.Grant
				if err := json.Unmarshal(e.Value, &grant); err != nil {
					return err
				}
				event, err := grant.GrantedRecord().Event()
				if err != nil {
					return err
				}
				if grantOp != nil {
					event.Plugin.Op, event.Plugin.Principal = grantOp.Op, grantOp.Principal
					event.Plugin.Method, event.Plugin.Status, event.Plugin.Digest = grantOp.Method, grantOp.Status, grantOp.Digest
				}
				if err := s.a.auditEvent(tx, event); err != nil {
					return err
				}
			}
			if err := tx.Put(pluginRegistrarName, rowID(e.Key), b); err != nil {
				return err
			}
		}
		return nil
	})
}

// heldRows splits what is held into rows: one per revoked permission,
// one per disabled instance.
func heldRows(h plugin.Held) map[string][]byte {
	parts := map[string]*plugin.Held{}
	part := func(key string) *plugin.Held {
		id := rowID(key)
		if parts[id] == nil {
			parts[id] = &plugin.Held{}
		}
		return parts[id]
	}
	for _, r := range h.Revokes {
		p := part("revoke\x00" + r.Instance + "\x00" + r.Generation.String() + "\x00" + r.Permission)
		p.Revokes = append(p.Revokes, r)
	}
	for _, d := range h.Disabled {
		p := part("disabled\x00" + d.Instance)
		p.Disabled = append(p.Disabled, d)
	}
	rows := make(map[string][]byte, len(parts))
	for id, p := range parts {
		b, _ := json.Marshal(p)
		rows[id] = b
	}
	return rows
}

// keepHeld writes the rows of h that changed since the last keep.
func (a *App) keepHeld(p *plugins, h plugin.Held) error {
	rows := heldRows(h)
	err := a.srv.Update(context.Background(), func(tx state.Tx) error {
		for id := range p.held {
			if _, ok := rows[id]; !ok {
				if err := tx.Delete(pluginHeldName, id); err != nil {
					return err
				}
			}
		}
		for id, b := range rows {
			if string(p.held[id]) == string(b) {
				continue
			}
			if err := tx.Put(pluginHeldName, id, b); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return errors.Join(errors.New("plugins: what this Node holds was not kept"), err)
	}
	p.held = rows
	return nil
}
