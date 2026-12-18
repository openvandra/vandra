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
	ChangedMs int64 `json:"changed_ms"`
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
	cur, rev, err := a.loadRouterDefault(ctx, p.reg)
	if err != nil || rev != (registrar.Revision{}) && cur.ChangedMs >= d.GetChangedMs() {
		return err
	}
	v := routerDefault{ChangedMs: d.GetChangedMs()}
	self := a.selfID()
	switch id := d.GetRouter(); {
	case id == "" || id == "manual":
	case a.inproc[id] != nil && p.reg.Fresh():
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
	if errors.Is(err, registrar.ErrConflict) {
		// Another import of the same or a newer setting came first.
		return nil
	}
	return err
}

// defaultRouter answers the router the Network's default names on this
// Node, as routerFor does.
func (a *App) defaultRouter(ctx context.Context, d *apppb.RouterSettings) (r router.Router, instance bool, why string) {
	p, err := a.pluginsLoaded()
	if err != nil {
		return nil, false, routeUnavailable
	}
	if err := a.importRouterDefault(ctx, d); err != nil {
		return nil, false, routeUnavailable
	}
	v, _, err := a.loadRouterDefault(ctx, p.reg)
	if err != nil {
		return nil, false, routeUnavailable
	}
	if v.Instance != "" {
		return a.routerFor(ctx, v.Instance)
	}
	self := a.selfID()
	name, ok := v.Nodes[self]
	if !ok {
		return nil, false, ""
	}
	// A router bound to a Node is never another Node's of the same id.
	if id, at, local := strings.Cut(name, "@"); local {
		if at != self || a.Routers[id] == nil {
			return nil, false, routeMissing
		}
		return a.Routers[id], false, ""
	}
	if a.inproc[name] == nil {
		return nil, false, routeMissing
	}
	return a.routerFor(ctx, name)
}

// checkRouterDefault refuses a default that cannot answer on every Node
// it covers, naming them: on a Node that is the Network's only one, an
// instance must be enabled here; otherwise each Node resolves the id on
// its own, and this Node checks its own.
func (a *App) checkRouterDefault(ctx context.Context, id string) error {
	if id == "" || id == "manual" {
		return nil
	}
	if r, _, _ := a.routerFor(ctx, id); r != nil {
		return nil
	}
	return invalid("router unavailable on Nodes: " + a.selfID())
}
