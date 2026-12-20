package app

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/Bowl42/vandra/internal/app/internal/registrar"
	"github.com/Bowl42/vandra/internal/apppb"
	"github.com/Bowl42/vandra/internal/router"
)

// routerDefaultKey is the control document's entry naming the Network's
// default router.
const routerDefaultKey = "router_default"

// routerDefault is the Network's default router: one Network instance,
// or a per-Node table naming, by Node, an instance or a router bound to
// that Node alone (id@node). Neither is the person's pick.
type routerDefault struct {
	Instance string            `json:"instance,omitempty"`
	Nodes    map[string]string `json:"nodes,omitempty"`
	// ChangedMs is the router-settings change it was taken from: a newer
	// one replaces it. It goes with router-settings, which the Network's
	// bootstrap retires.
	Shared    []byte `json:"shared,omitempty"`
	Hash      string `json:"hash"`
	ChangedMs int64  `json:"changed_ms"`
}

func (a *App) loadRouterDefault(ctx context.Context, reg registrar.Registrar) (routerDefault, registrar.Revision, error) {
	e, err := reg.Get(ctx, routerDefaultKey)
	if err != nil || e.Revision == (registrar.Revision{}) {
		return routerDefault{}, registrar.Revision{}, err
	}
	var v routerDefault
	if err := json.Unmarshal(e.Value, &v); err != nil {
		return routerDefault{}, registrar.Revision{}, err
	}
	return v, e.Revision, nil
}

// importRouterDefault takes the router-settings value d into the entry
// if it is newer: an instance on a Node that is the Network's only one
// is the Network instance; anything else is resolved on each Node, as
// router-settings always was.
func (a *App) importRouterDefault(ctx context.Context, d *apppb.RouterSettings) error {
	p, err := a.pluginsLoaded()
	if err != nil {
		return err
	}
	for range 3 {
		cur, rev, err := a.loadRouterDefault(ctx, p.reg)
		if err != nil || rev != (registrar.Revision{}) && !newerRouter(d, cur.ChangedMs, cur.Hash) {
			return err
		}
		err = a.commitRouter(ctx, p, rev, d)
		if !errors.Is(err, registrar.ErrConflict) {
			return err
		}
	}
	return registrar.ErrConflict
}

func (a *App) commitRouter(ctx context.Context, p *plugins, rev registrar.Revision, d *apppb.RouterSettings) error {
	v := routerDefault{ChangedMs: d.ChangedMs, Hash: routerHash(d)}
	if d.ExplicitDefault {
		b, err := deterministic.Marshal(d)
		if err != nil {
			return err
		}
		v.Shared = b
	}
	self := a.selfID()
	switch id := d.Router; {
	case len(d.Nodes) > 0:
		v.Nodes = d.Nodes
	case id == "" || id == "manual":
	case d.ExplicitDefault || a.inproc[id] != nil && p.reg.Fresh():
		v.Instance = id
	case a.inproc[id] != nil:
		v.Nodes = map[string]string{self: id}
	default:
		v.Nodes = map[string]string{self: id + "@" + self}
	}
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = p.reg.Commit(ctx, registrar.Command{Kind: registrar.KindPut, Key: routerDefaultKey, IfRevision: rev, Value: b})
	return err
}

// defaultRouter answers the router the Network's default names on this
// Node, as routerFor does.
func (a *App) defaultRouter(ctx context.Context, d *apppb.RouterSettings) (r router.Router, instance bool, why, id string) {
	id = d.Router
	if row := d.Nodes[a.selfID()]; row != "" {
		id, _, _ = strings.Cut(row, "@")
	}
	p, err := a.pluginsLoaded()
	if err != nil || a.importRouterDefault(ctx, d) != nil {
		return nil, false, routeUnavailable, id
	}
	v, _, err := a.loadRouterDefault(ctx, p.reg)
	if err != nil {
		return nil, false, routeUnavailable, id
	}
	self := a.selfID()
	name := v.Instance
	if name == "" {
		name = v.Nodes[self]
	}
	if name == "" {
		if len(v.Nodes) > 0 {
			return nil, false, routeMissing, ""
		}
		return nil, false, "", ""
	}
	id, at, local := strings.Cut(name, "@")
	if local {
		if at != self || a.Routers[id] == nil {
			return nil, false, routeMissing, id
		}
		return a.Routers[id], false, "", id
	}
	if a.inproc[id] == nil {
		return nil, false, routeMissing, id
	}
	r, instance, why = a.routerFor(ctx, id)
	return r, instance, why, id
}
