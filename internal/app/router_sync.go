package app

import (
	"context"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/registrar"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	sharedRouterQuery  = "router.shared"
	routerChangedQuery = "router.changed"
)

// readSharedRouter reads another Node's setting; false where it never
// held one.
func (p *plugins) readSharedRouter(b []byte, now time.Time) (*apppb.RouterSettings, bool, error) {
	d := &apppb.RouterSettings{}
	if len(b) > registrar.MaxEntry || proto.Unmarshal(b, d) != nil {
		return nil, false, invalid("malformed setting")
	}
	if proto.Size(d) == 0 {
		return nil, false, nil
	}
	if _, err := p.routerEntry(d, uri.ID{}.String(), false, false); err != nil || d.GetChangedMs() <= 0 || d.GetChangedMs() > now.Add(maxRelaySkew).UnixMilli() {
		return nil, false, invalid("malformed setting")
	}
	return d, true, nil
}

type routerSharer struct{ a *App }

func (q routerSharer) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	if proto.Unmarshal(args, &apppb.GetSharedRouter{}) != nil {
		return nil, invalid("malformed query")
	}
	var d *apppb.RouterSettings
	if err := q.a.srv.Update(ctx, func(tx state.Tx) (err error) {
		d, err = loadRouterSettings(tx)
		return err
	}); err != nil {
		return nil, err
	}
	return proto.Marshal(d)
}

type routerTold struct{ a *App }

func (q routerTold) Query(_ context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	if proto.Unmarshal(args, &apppb.RouterChanged{}) != nil {
		return nil, invalid("malformed query")
	}
	signal(q.a.routerPull)
	return nil, nil
}

// routerSyncLoop takes the other Nodes' setting at start, every
// few minutes and when one says it changed, and tells them when this
// Node's changes.
func (a *App) routerSyncLoop(ctx context.Context) {
	if a.Nodes == nil {
		return
	}
	tick := time.NewTicker(syncEvery)
	defer tick.Stop()
	a.pullAllRouters(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			a.pullAllRouters(ctx)
		case <-a.routerPull:
			a.pullAllRouters(ctx)
		case <-a.routerChanged:
			// The change commits before the others are told of it.
			select {
			case <-ctx.Done():
				return
			case <-time.After(syncSettle):
			}
			a.eachOtherNode(ctx, func(ctx context.Context, cl *state.Client) {
				_, _ = cl.Query(ctx, routerChangedQuery, nil)
			})
		}
	}
}

func (a *App) pullAllRouters(ctx context.Context) {
	a.eachOtherNode(ctx, func(ctx context.Context, cl *state.Client) {
		b, err := cl.Query(ctx, sharedRouterQuery, nil)
		if err != nil {
			return
		}
		if err := a.receiveRouter(ctx, b); err != nil {
			// Leave both copies untouched for the next pull.
			return
		}
	})
}

// registrarStore publishes the shared setting in the entry transaction.
func (a *App) receiveRouter(ctx context.Context, b []byte) error {
	p, err := a.pluginsLoaded()
	if err != nil {
		return err
	}
	theirs, ok, err := p.readSharedRouter(b, time.Now())
	if err != nil || !ok {
		return err
	}
	var held *apppb.RouterSettings
	if err := a.srv.Update(ctx, func(tx state.Tx) (err error) { held, err = loadRouterSettings(tx); return err }); err != nil {
		return err
	}
	if !newerRouter(theirs, held.ChangedMs, routerHash(held)) {
		return nil
	}
	return a.importRouterDefault(ctx, theirs)
}
