package app

import (
	"context"
	"time"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	sharedDefaultsQuery  = "child_defaults.shared"
	defaultsChangedQuery = "child_defaults.changed"
)

// readSharedDefaults reads another Node's setting; false where it never
// held one.
func readSharedDefaults(b []byte, now time.Time) (*apppb.ChildDefaults, bool, error) {
	d := &apppb.ChildDefaults{}
	if proto.Unmarshal(b, d) != nil {
		return nil, false, invalid("malformed setting")
	}
	if d.GetChangedMs() == 0 && emptyDefaults(d) {
		return nil, false, nil
	}
	if err := cleanDefaults(d); err != nil || d.GetChangedMs() <= 0 || d.GetChangedMs() > now.Add(maxRelaySkew).UnixMilli() {
		return nil, false, invalid("malformed setting")
	}
	return d, true, nil
}

type defaultsSharer struct{ a *App }

func (q defaultsSharer) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	if !q.a.networkNode(peer) {
		return nil, &state.Rejection{Code: "forbidden", Message: "only the Network's Nodes share what started sessions run"}
	}
	if proto.Unmarshal(args, &apppb.GetSharedChildDefaults{}) != nil {
		return nil, invalid("malformed query")
	}
	var d *apppb.ChildDefaults
	if err := q.a.srv.Update(ctx, func(tx state.Tx) (err error) {
		d, err = loadChildDefaults(tx, childDefaults, childDefaultsID)
		return err
	}); err != nil {
		return nil, err
	}
	return proto.Marshal(d)
}

type defaultsTold struct{ a *App }

func (q defaultsTold) Query(_ context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	if !q.a.networkNode(peer) {
		return nil, &state.Rejection{Code: "forbidden", Message: "only the Network's Nodes share what started sessions run"}
	}
	if proto.Unmarshal(args, &apppb.ChildDefaultsChanged{}) != nil {
		return nil, invalid("malformed query")
	}
	signal(q.a.childDefaultsPull)
	return nil, nil
}

// childDefaultsSyncLoop takes the other Nodes' setting at start, every
// few minutes and when one says it changed, and tells them when this
// Node's changes.
func (a *App) childDefaultsSyncLoop(ctx context.Context) {
	if a.Nodes == nil {
		return
	}
	tick := time.NewTicker(syncEvery)
	defer tick.Stop()
	a.pullAllDefaults(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			a.pullAllDefaults(ctx)
		case <-a.childDefaultsPull:
			a.pullAllDefaults(ctx)
		case <-a.childDefaultsChanged:
			// The change commits before the others are told of it.
			select {
			case <-ctx.Done():
				return
			case <-time.After(syncSettle):
			}
			a.eachOtherNode(ctx, func(ctx context.Context, cl *state.Client) {
				_, _ = cl.Query(ctx, defaultsChangedQuery, nil)
			})
		}
	}
}

func (a *App) pullAllDefaults(ctx context.Context) {
	a.eachOtherNode(ctx, func(ctx context.Context, cl *state.Client) {
		b, err := cl.Query(ctx, sharedDefaultsQuery, nil)
		if err != nil {
			return
		}
		theirs, ok, err := readSharedDefaults(b, time.Now())
		if err != nil || !ok {
			return
		}
		_ = a.srv.Update(ctx, func(tx state.Tx) error {
			_, err := takeChildDefaults(tx, theirs)
			return err
		})
	})
}
