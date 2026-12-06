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
	sharedAntigravityQuery  = "antigravity.shared"
	antigravityChangedQuery = "antigravity.changed"
)

// readSharedAntigravity reads another Node's setting; false where it never
// held one.
func readSharedAntigravity(b []byte, now time.Time) (*apppb.Antigravity, bool, error) {
	d := &apppb.Antigravity{}
	if proto.Unmarshal(b, d) != nil {
		return nil, false, invalid("malformed setting")
	}
	if d.GetChangedMs() == 0 && !d.GetAcp() {
		return nil, false, nil
	}
	if err := cleanAntigravity(d); err != nil || d.GetChangedMs() <= 0 || d.GetChangedMs() > now.Add(maxRelaySkew).UnixMilli() {
		return nil, false, invalid("malformed setting")
	}
	return d, true, nil
}

type antigravitySharer struct{ a *App }

func (q antigravitySharer) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	if !q.a.networkNode(peer) {
		return nil, &state.Rejection{Code: "forbidden", Message: "only the Network's Nodes share Antigravity mode"}
	}
	if proto.Unmarshal(args, &apppb.GetSharedAntigravity{}) != nil {
		return nil, invalid("malformed query")
	}
	var d *apppb.Antigravity
	if err := q.a.srv.Update(ctx, func(tx state.Tx) (err error) {
		d, err = loadAntigravity(tx)
		return err
	}); err != nil {
		return nil, err
	}
	return proto.Marshal(d)
}

type antigravityTold struct{ a *App }

func (q antigravityTold) Query(_ context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	if !q.a.networkNode(peer) {
		return nil, &state.Rejection{Code: "forbidden", Message: "only the Network's Nodes share Antigravity mode"}
	}
	if proto.Unmarshal(args, &apppb.AntigravityChanged{}) != nil {
		return nil, invalid("malformed query")
	}
	signal(q.a.antigravityPull)
	return nil, nil
}

// antigravitySyncLoop takes the other Nodes' mode at start, every
// few minutes and when one says it changed, and tells them when this
// Node's changes.
func (a *App) antigravitySyncLoop(ctx context.Context) {
	tick := time.NewTicker(syncEvery)
	defer tick.Stop()
	a.pullAllAntigravity(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			a.pullAllAntigravity(ctx)
		case <-a.antigravityPull:
			a.pullAllAntigravity(ctx)
		case <-a.antigravityChanged:
			a.antigravityUpdated(ctx)
			// The change commits before the others are told of it.
			select {
			case <-ctx.Done():
				return
			case <-time.After(syncSettle):
			}
			a.antigravityEachNode(ctx, func(ctx context.Context, cl *state.Client) {
				_, _ = cl.Query(ctx, antigravityChangedQuery, nil)
			})
		}
	}
}

func (a *App) pullAllAntigravity(ctx context.Context) {
	a.antigravityEachNode(ctx, func(ctx context.Context, cl *state.Client) {
		b, err := cl.Query(ctx, sharedAntigravityQuery, nil)
		if err != nil {
			return
		}
		theirs, ok, err := readSharedAntigravity(b, time.Now())
		if err != nil || !ok {
			return
		}
		var changed bool
		_ = a.srv.Update(ctx, func(tx state.Tx) (err error) {
			changed, err = takeAntigravity(tx, theirs)
			return err
		})
		if changed {
			a.antigravityUpdated(ctx)
		}
	})
}

func (a *App) antigravityEachNode(ctx context.Context, f func(context.Context, *state.Client)) {
	if a.Nodes != nil {
		a.eachOtherNode(ctx, f)
	}
}
