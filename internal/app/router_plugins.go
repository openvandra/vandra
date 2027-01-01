package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/plugin"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/router"
	"google.golang.org/protobuf/proto"
)

func shippedRouters() (map[string]router.Router, error) {
	manifests, err := plugin.Shipped()
	if err != nil {
		return nil, err
	}
	return bindRouters(manifests)
}

func bindRouters(manifests map[string]*plugin.Manifest) (map[string]router.Router, error) {
	routers := map[string]router.Router{}
	for _, m := range manifests {
		if m.Kind() != plugin.KindRouter || m.Driver != plugin.DriverInproc {
			continue
		}
		r, err := router.Bind(m.ID, m.Name, m.Contributes[plugin.KindRouter])
		if err != nil {
			return nil, fmt.Errorf("%s: %w", m.ID, err)
		}
		routers[m.ID] = r
	}
	return routers, nil
}

// HasShippedRouter reserves the instance ID before external commands start.
func (a *App) HasShippedRouter(id string) bool { return a.inproc[id] != nil }

// hosted reports whether this Node runs in as a plugin: the shipped
// routers and automatic compaction policy, in process.
func (p *plugins) hosted(in plugin.Instance) bool {
	m := p.manifests[in.ID]
	return m != nil && (m.Kind() == plugin.KindRouter || m.Kind() == plugin.KindCompactPolicy) && m.Driver == plugin.DriverInproc
}

// Why a turn was routed by the person's pick though a router was named.
const (
	routeMissing     = "missing"
	routeDisabled    = "disabled"
	routeNotHosted   = "not hosted"
	routeUnavailable = "unavailable"
)

// routerFor answers the router id names on this Node: nil for the
// person's pick ("" or "manual"), or with why it cannot answer. instance
// says id names a plugin instance.
func (a *App) routerFor(ctx context.Context, id string) (r router.Router, instance bool, why string) {
	if id == "" || id == "manual" {
		return nil, false, ""
	}
	if r, ok := a.inproc[id]; ok {
		p, err := a.pluginsLoaded()
		if err != nil {
			return nil, true, routeUnavailable
		}
		in, err := p.grants.Enabled(ctx, id)
		switch {
		case errors.Is(err, plugin.ErrDisabled):
			return nil, true, routeDisabled
		case err != nil:
			return nil, true, routeUnavailable
		case !p.hosted(in):
			return nil, true, routeNotHosted
		}
		return r, true, ""
	}
	if r := a.Routers[id]; r != nil {
		return r, false, ""
	}
	return nil, false, routeMissing
}

// routerKnown reports whether id may be chosen as a router on this Node.
func (a *App) routerKnown(ctx context.Context, id string) bool {
	if _, ok := a.inproc[id]; ok {
		return true
	}
	r, _, _ := a.routerFor(ctx, id)
	return r != nil || id == "" || id == "manual"
}

func (a *App) publishRouters(ctx context.Context) error {
	a.routerMu.Lock()
	defer a.routerMu.Unlock()
	return a.publishRoutersLocked(ctx)
}

func (a *App) publishRoutersLocked(ctx context.Context) error {
	ready := map[string]router.Router{}
	for id := range a.inproc {
		ready[id], _, _ = a.routerFor(ctx, id)
	}
	return a.srv.Update(ctx, func(tx state.Tx) error {
		for id, r := range ready {
			if r == nil {
				if err := tx.Delete(routersName, id); err != nil {
					return err
				}
				continue
			}
			if err := putRouterInfo(tx, id, r.Info(), true); err != nil {
				return err
			}
		}
		for id, r := range a.Routers {
			if err := putRouterInfo(tx, id, r.Info(), false); err != nil {
				return err
			}
		}
		return nil
	})
}

func putRouterInfo(tx state.Tx, id string, info router.RouterInfo, instance bool) error {
	return putMessage(tx, routersName, id, &apppb.RouterInfo{Id: id, Name: info.Name, Capabilities: info.Capabilities, NetworkInstance: proto.Bool(instance)})
}

// routeCounted adds one decision of instance id to its stats.
func (a *App) routeCounted(id string, took time.Duration, err error) {
	p, perr := a.pluginsLoaded()
	if perr != nil {
		return
	}
	why := ""
	if err != nil {
		why = routerFailure(err)
	}
	timedOut := errors.Is(err, context.DeadlineExceeded)
	p.stats.get(id).call(took, why, err != nil && !timedOut, timedOut)
}
