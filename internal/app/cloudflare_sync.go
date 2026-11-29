package app

import (
	"context"
	"time"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// The Nodes of a Network share the Cloudflare token, so that any of them
// can update, repair or delete the relay Worker. Each asks the others for
// the token they hold, at start, every few minutes and when told of a
// change, and takes it if newer; the last change wins, and a removal is
// kept so that it wins over older copies. Only the Network's Nodes ask.
const (
	sharedCloudflareQuery  = "relays.cloudflare.shared"
	cloudflareChangedQuery = "relays.cloudflare.changed"
)

// changeCloudflare keeps next as this Node's change to the Network's token,
// changed now or just after the one it replaces if this Node's clock is
// behind, and tells the other Nodes.
func (a *App) changeCloudflare(next cloudflareToken) error {
	a.cf.file.Lock()
	defer a.cf.file.Unlock()
	held := loadCloudflareToken(a.CloudflareFile)
	next.ChangedMs = max(time.Now().UnixMilli(), held.ChangedMs+1)
	if err := saveCloudflareToken(a.CloudflareFile, next); err != nil {
		return err
	}
	signal(a.cloudflareChanged)
	return nil
}

// takeCloudflare keeps another Node's token or removal in place of this
// Node's, if newer.
func (a *App) takeCloudflare(theirs cloudflareToken) error {
	a.cf.file.Lock()
	defer a.cf.file.Unlock()
	if !cloudflareNewer(theirs, loadCloudflareToken(a.CloudflareFile)) {
		return nil
	}
	if err := saveCloudflareToken(a.CloudflareFile, theirs); err != nil {
		return err
	}
	signal(a.cloudflareChanged)
	signal(a.cf.poke)
	return nil
}

// readSharedCloudflare reads the token another Node sent; ok is false if
// it holds none.
func readSharedCloudflare(b []byte, now time.Time) (cloudflareToken, bool, error) {
	m := &apppb.SharedCloudflare{}
	if proto.Unmarshal(b, m) != nil {
		return cloudflareToken{}, false, invalid("malformed Cloudflare token")
	}
	c := cloudflareToken{Token: m.GetToken(), Account: m.GetAccount(), Script: m.GetScript(), Zone: m.GetZone(), Host: m.GetHost(), ChangedMs: m.GetChangedMs(), Removed: m.GetRemoved()}
	if c == (cloudflareToken{}) {
		return c, false, nil
	}
	if !c.valid() || c.ChangedMs > now.Add(maxRelaySkew).UnixMilli() {
		return cloudflareToken{}, false, invalid("malformed Cloudflare token")
	}
	return c, true, nil
}

type cloudflareSharer struct{ a *App }

func (q cloudflareSharer) Query(_ context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	if !q.a.networkNode(peer) {
		return nil, &state.Rejection{Code: "forbidden", Message: "only the Network's Nodes share the Cloudflare token"}
	}
	if proto.Unmarshal(args, &apppb.GetSharedCloudflare{}) != nil {
		return nil, invalid("malformed query")
	}
	if q.a.CloudflareFile == "" {
		return nil, &state.Rejection{Code: "unavailable", Message: "this Node keeps no Cloudflare token"}
	}
	q.a.cf.file.Lock()
	c := loadCloudflareToken(q.a.CloudflareFile)
	q.a.cf.file.Unlock()
	return proto.Marshal(&apppb.SharedCloudflare{Token: c.Token, Account: c.Account, Script: c.Script, Zone: c.Zone, Host: c.Host, ChangedMs: c.ChangedMs, Removed: c.Removed})
}

type cloudflareTold struct{ a *App }

func (q cloudflareTold) Query(_ context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	if !q.a.networkNode(peer) {
		return nil, &state.Rejection{Code: "forbidden", Message: "only the Network's Nodes share the Cloudflare token"}
	}
	if proto.Unmarshal(args, &apppb.CloudflareChanged{}) != nil {
		return nil, invalid("malformed query")
	}
	signal(q.a.cloudflarePull)
	return nil, nil
}

// cloudflareSyncLoop takes the other Nodes' token at start, every few
// minutes and when one says it changed, and tells them when this Node's
// changes.
func (a *App) cloudflareSyncLoop(ctx context.Context) {
	if a.CloudflareFile == "" || a.Nodes == nil {
		return
	}
	tick := time.NewTicker(syncEvery)
	defer tick.Stop()
	a.pullAllCloudflare(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			a.pullAllCloudflare(ctx)
		case <-a.cloudflarePull:
			a.pullAllCloudflare(ctx)
		case <-a.cloudflareChanged:
			a.eachOtherNode(ctx, func(ctx context.Context, cl *state.Client) {
				_, _ = cl.Query(ctx, cloudflareChangedQuery, nil)
			})
		}
	}
}

func (a *App) pullAllCloudflare(ctx context.Context) {
	a.eachOtherNode(ctx, func(ctx context.Context, cl *state.Client) {
		b, err := cl.Query(ctx, sharedCloudflareQuery, nil)
		if err != nil {
			return
		}
		if theirs, ok, err := readSharedCloudflare(b, time.Now()); err == nil && ok {
			_ = a.takeCloudflare(theirs)
		}
	})
}
