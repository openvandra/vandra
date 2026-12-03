package app

import (
	"context"
	"time"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	sharedRouterQuery  = "router.shared"
	routerChangedQuery = "router.changed"
)

// readSharedRouter reads another Node's setting; false where it never
// held one.
func readSharedRouter(b []byte, now time.Time) (*apppb.RouterSettings, bool, error) {
	d := &apppb.RouterSettings{}
	if proto.Unmarshal(b, d) != nil {
		return nil, false, invalid("malformed setting")
	}
	if d.GetChangedMs() == 0 && d.GetRouter() == "" {
		return nil, false, nil
	}
	if err := cleanRouter(d.GetRouter()); err != nil || d.GetChangedMs() <= 0 || d.GetChangedMs() > now.Add(maxRelaySkew).UnixMilli() {
		return nil, false, invalid("malformed setting")
	}
	return d, true, nil
}

type routerSharer struct{ a *App }

func (q routerSharer) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	if !q.a.networkNode(peer) {
		return nil, &state.Rejection{Code: "forbidden", Message: "only the Network's Nodes share router settings"}
	}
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
	if !q.a.networkNode(peer) {
		return nil, &state.Rejection{Code: "forbidden", Message: "only the Network's Nodes share router settings"}
	}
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
		theirs, ok, err := readSharedRouter(b, time.Now())
		if err != nil || !ok {
			return
		}
		_ = a.srv.Update(ctx, func(tx state.Tx) error {
			_, err := takeRouterSettings(tx, theirs)
			return err
		})
	})
}
