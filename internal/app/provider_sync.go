package app

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"math"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// The Nodes of a Network share their endpoint providers, keys included.
// Each asks the others what they hold, at start, every few minutes and
// when told of a change, and takes whatever is newer; the last change
// wins. A removal is kept for a while so that it wins over older copies.
//
// A local provider is its Node's alone and is never offered. Turning a
// shared one local is, to the other Nodes, its removal; the owning Node
// keeps the removal but not for itself, and takes no other Node's copy
// in place of its own. Keeping a key on one Node is a choice of where it
// may be used, so it wins over an edit made elsewhere before that Node
// heard of it, and over a copy a Node out of reach for longer than a
// removal is kept brings back: seeing a copy newer than its removal, the
// owning Node removes it again at that copy's time. Turned shared again,
// it is a change like any other, newer than the removal, and spreads.
const (
	providerRemoved = "provider_removed"
	stampsQuery     = "providers.stamps"
	pullQuery       = "providers.pull"
	changedQuery    = "providers.changed"
	maxRemoved      = 256
	keepRemoved     = 30 * 24 * time.Hour
	syncEvery       = 2 * time.Minute
	// syncSettle lets a change commit before the others are told of it.
	syncSettle  = 500 * time.Millisecond
	syncTimeout = 20 * time.Second
)

// sharedKind tells whether providers of kind k are shared with the Network's
// other Nodes: endpoints and accounts are, while a bridge is this Node's.
func sharedKind(k apppb.ProviderKind) bool {
	return k == apppb.ProviderKind_PROVIDER_KIND_ENDPOINT || k == apppb.ProviderKind_PROVIDER_KIND_ACCOUNT
}

// networkShared tells whether p is shared with the Network's other Nodes.
func networkShared(p *apppb.Provider) bool { return sharedKind(p.GetKind()) && !p.GetLocal() }

// A revision must leave room for a subsequent Node-owned change.
func validProviderTime(at int64) bool { return at > 0 && at < math.MaxInt64 }

func putRemoved(tx state.Tx, id string, at int64) error {
	if !validProviderTime(at) {
		return invalid("provider revision is out of range")
	}
	b, err := proto.Marshal(&apppb.ProviderRemoved{Id: id, AtMs: at})
	if err != nil {
		return err
	}
	return tx.Put(providerRemoved, id, b)
}

func loadRemoved(tx state.Tx, id string) (*apppb.ProviderRemoved, error) {
	b, ok, err := tx.Get(providerRemoved, id)
	if err != nil || !ok {
		return nil, err
	}
	r := &apppb.ProviderRemoved{}
	return r, proto.Unmarshal(b, r)
}

// providerSum sums all of a shared provider, its key included, so that two
// Nodes holding the same agree on it.
func providerSum(p *apppb.Provider, secret []byte) []byte {
	// What each Node lists for itself is not shared.
	p = proto.CloneOf(p)
	p.Listed, p.ListedMs, p.Families, p.KeyVersion, p.MoveSource = nil, 0, nil, "", nil
	b, _ := proto.MarshalOptions{Deterministic: true}.Marshal(p)
	h := sha256.New()
	h.Write(b)
	h.Write([]byte{0})
	h.Write(secret)
	return h.Sum(nil)[:16]
}

// newer tells whether version x of a shared provider replaces y.
func newer(x, y *apppb.ProviderStamp) bool {
	return x.GetAtMs() > y.GetAtMs() || x.GetAtMs() == y.GetAtMs() && bytes.Compare(x.GetSum(), y.GetSum()) > 0
}

// sharedProviders reads this Node's shared providers with their keys, and
// its removals.
func (a *App) sharedProviders(ctx context.Context) (map[string]*apppb.SharedProvider, []*apppb.ProviderRemoved, error) {
	var ids []string
	err := a.eachEntity(ctx, providers, func(b []byte) {
		p := &apppb.Provider{}
		if proto.Unmarshal(b, p) == nil && networkShared(p) {
			ids = append(ids, p.GetId())
		}
	})
	if err != nil {
		return nil, nil, err
	}
	// A save writes a key and its row in one update: read each row again,
	// with its key, within one too, so that a key a save made local is
	// never paired with the row it replaced.
	held := map[string]*apppb.SharedProvider{}
	err = a.srv.Update(ctx, func(tx state.Tx) error {
		for _, id := range ids {
			p, err := loadProvider(tx, id)
			if isNotFound(err) {
				continue
			}
			if err != nil {
				return err
			}
			if !networkShared(p) {
				continue
			}
			if secret, err := os.ReadFile(a.keyFile(p)); err == nil {
				// Which file keeps it is this Node's own.
				p.KeyVersion, p.MoveSource = "", nil
				held[id] = &apppb.SharedProvider{Provider: p, Secret: string(secret)}
			}
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	var removed []*apppb.ProviderRemoved
	err = a.eachEntity(ctx, providerRemoved, func(b []byte) {
		r := &apppb.ProviderRemoved{}
		if proto.Unmarshal(b, r) == nil {
			removed = append(removed, r)
		}
	})
	return held, removed, err
}

func (a *App) providerStamps(ctx context.Context) (map[string]*apppb.ProviderStamp, error) {
	held, removed, err := a.sharedProviders(ctx)
	if err != nil {
		return nil, err
	}
	stamps := map[string]*apppb.ProviderStamp{}
	for _, r := range removed {
		stamps[r.GetId()] = &apppb.ProviderStamp{Id: r.GetId(), AtMs: r.GetAtMs(), Removed: true}
	}
	for id, sp := range held {
		stamps[id] = &apppb.ProviderStamp{Id: id, AtMs: sp.GetProvider().GetUpdatedMs(), Sum: providerSum(sp.GetProvider(), []byte(sp.GetSecret()))}
	}
	return stamps, nil
}

type providerStamper struct{ a *App }

func (q providerStamper) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	if !q.a.networkNode(peer) {
		return nil, &state.Rejection{Code: "forbidden", Message: "only the Network's Nodes share providers"}
	}
	if proto.Unmarshal(args, &apppb.ListProviderStamps{}) != nil {
		return nil, invalid("malformed query")
	}
	stamps, err := q.a.providerStamps(ctx)
	if err != nil {
		return nil, err
	}
	out := &apppb.ProviderStamps{}
	for _, s := range stamps {
		out.Stamps = append(out.Stamps, s)
	}
	return proto.Marshal(out)
}

type providerPuller struct{ a *App }

func (q providerPuller) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	if !q.a.networkNode(peer) {
		return nil, &state.Rejection{Code: "forbidden", Message: "only the Network's Nodes share providers"}
	}
	m := &apppb.PullProviders{}
	if proto.Unmarshal(args, m) != nil || len(m.GetIds()) > maxProviders {
		return nil, invalid("malformed query")
	}
	held, _, err := q.a.sharedProviders(ctx)
	if err != nil {
		return nil, err
	}
	out := &apppb.SharedProviders{}
	for _, id := range m.GetIds() {
		if sp, ok := held[id]; ok {
			out.Providers = append(out.Providers, sp)
		}
	}
	return proto.Marshal(out)
}

type providersTold struct{ a *App }

func (q providersTold) Query(_ context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	if !q.a.networkNode(peer) {
		return nil, &state.Rejection{Code: "forbidden", Message: "only the Network's Nodes share providers"}
	}
	if proto.Unmarshal(args, &apppb.ProvidersChanged{}) != nil {
		return nil, invalid("malformed query")
	}
	signal(q.a.providersPull)
	return nil, nil
}

// providerSyncLoop takes the other Nodes' shared providers at start, every
// few minutes and when one says they changed, and tells them when this
// Node's change.
func (a *App) providerSyncLoop(ctx context.Context) {
	if a.Secrets == "" || a.Nodes == nil {
		return
	}
	tick := time.NewTicker(syncEvery)
	defer tick.Stop()
	a.pullAllProviders(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			_ = a.pruneRemoved(ctx)
			a.pullAllProviders(ctx)
		case <-a.providersPull:
			a.pullAllProviders(ctx)
		case <-a.providersChanged:
			select {
			case <-ctx.Done():
				return
			case <-time.After(syncSettle):
			}
			a.eachOtherNode(ctx, func(ctx context.Context, cl *state.Client) {
				_, _ = cl.Query(ctx, changedQuery, nil)
			})
		}
	}
}

// eachOtherNode runs f with each other Node of the Network it can reach,
// all at once, each within syncTimeout.
func (a *App) eachOtherNode(ctx context.Context, f func(context.Context, *state.Client)) {
	var wg sync.WaitGroup
	for _, n := range a.Nodes.Others() {
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(ctx, syncTimeout)
			defer cancel()
			if cl, err := a.Nodes.Client(ctx, n.ID); err == nil {
				f(ctx, cl)
			}
		})
	}
	wg.Wait()
}

func (a *App) pullAllProviders(ctx context.Context) {
	a.eachOtherNode(ctx, func(ctx context.Context, cl *state.Client) {
		_ = a.pullProviders(ctx, cl)
	})
}

// pullProviders takes from the Node at cl the shared providers and the
// removals newer than this Node's.
func (a *App) pullProviders(ctx context.Context, cl *state.Client) error {
	b, err := cl.Query(ctx, stampsQuery, nil)
	if err != nil {
		return err
	}
	theirs := &apppb.ProviderStamps{}
	if err := proto.Unmarshal(b, theirs); err != nil {
		return err
	}
	if len(theirs.GetStamps()) > maxProviders+maxRemoved {
		return invalid("too many providers")
	}
	ours, err := a.providerStamps(ctx)
	if err != nil {
		return err
	}
	local, err := a.localProviders(ctx)
	if err != nil {
		return err
	}
	var want []string
	wanted := map[string]*apppb.ProviderStamp{}
	for _, t := range theirs.GetStamps() {
		if !validID(t.GetId()) || !validProviderTime(t.GetAtMs()) {
			continue
		}
		o := ours[t.GetId()]
		switch {
		case local[t.GetId()]:
			if !t.GetRemoved() && (o == nil || t.GetAtMs() > o.GetAtMs()) {
				_ = a.srv.Update(ctx, func(tx state.Tx) error { return a.keepLocal(tx, t.GetId(), t.GetAtMs()) })
			}
		case t.GetRemoved():
			if o == nil || !o.GetRemoved() && t.GetAtMs() >= o.GetAtMs() || o.GetRemoved() && t.GetAtMs() > o.GetAtMs() {
				_ = a.srv.Update(ctx, func(tx state.Tx) error { return a.takeRemoved(tx, t.GetId(), t.GetAtMs()) })
			}
		case o == nil || o.GetRemoved() && t.GetAtMs() > o.GetAtMs() || !o.GetRemoved() && newer(t, o):
			if len(want) < maxProviders {
				want = append(want, t.GetId())
				wanted[t.GetId()] = t
			}
		}
	}
	if len(want) == 0 {
		return nil
	}
	if b, err = cl.Query(ctx, pullQuery, mustMarshal(&apppb.PullProviders{Ids: want})); err != nil {
		return err
	}
	got := &apppb.SharedProviders{}
	if err := proto.Unmarshal(b, got); err != nil {
		return err
	}
	for _, sp := range got.GetProviders() {
		if wanted[sp.GetProvider().GetId()] == nil {
			continue
		}
		_ = a.srv.Update(ctx, func(tx state.Tx) error { return a.takeProvider(tx, sp) })
	}
	return nil
}

// takeProvider keeps another Node's shared provider in place of this
// Node's, if it is newer.
func (a *App) takeProvider(tx state.Tx, sp *apppb.SharedProvider) error {
	p := sp.GetProvider()
	if !validProviderTime(p.GetUpdatedMs()) {
		return invalid("provider revision is out of range")
	}
	if !networkShared(p) {
		return invalid("only endpoints and accounts are shared")
	}
	theirs := &apppb.ProviderStamp{AtMs: p.GetUpdatedMs(), Sum: providerSum(p, []byte(sp.GetSecret()))}
	if r, err := loadRemoved(tx, p.GetId()); err != nil || r != nil && r.GetAtMs() >= theirs.GetAtMs() {
		return err
	}
	old, err := loadProvider(tx, p.GetId())
	switch {
	case isNotFound(err):
	case err != nil:
		return err
	case !networkShared(old):
		return nil
	default:
		secret, err := os.ReadFile(a.keyFile(old))
		if err == nil && !newer(theirs, &apppb.ProviderStamp{AtMs: old.GetUpdatedMs(), Sum: providerSum(old, secret)}) {
			return nil
		}
	}
	return a.saveProviderAt(tx, &apppb.SaveProvider{Id: p.GetId(), Name: p.GetName(), Kind: p.GetKind(),
		Target: p.GetTarget(), Dialects: p.GetDialects(), Secret: sp.GetSecret(), Models: p.GetModels(), NoKey: p.GetNoKey()}, p.GetUpdatedMs())
}

// takeRemoved removes this Node's copy of a shared provider another Node
// removed at at, unless it changed since, and keeps the removal.
func (a *App) takeRemoved(tx state.Tx, id string, at int64) error {
	if !validProviderTime(at) {
		return invalid("provider revision is out of range")
	}
	old, err := loadProvider(tx, id)
	switch {
	case isNotFound(err):
	case err != nil:
		return err
	case !networkShared(old) || old.GetUpdatedMs() > at:
		return nil
	default:
		if err := a.removeProvider(tx, id); err != nil {
			return err
		}
	}
	if r, err := loadRemoved(tx, id); err != nil || r != nil && r.GetAtMs() >= at {
		return err
	}
	if err := putRemoved(tx, id, at); err != nil {
		return err
	}
	signal(a.providersChanged)
	return nil
}

// localProviders are the ids of this Node's local providers.
func (a *App) localProviders(ctx context.Context) (map[string]bool, error) {
	local := map[string]bool{}
	err := a.eachEntity(ctx, providers, func(b []byte) {
		p := &apppb.Provider{}
		if proto.Unmarshal(b, p) == nil && sharedKind(p.GetKind()) && p.GetLocal() {
			local[p.GetId()] = true
		}
	})
	return local, err
}

// keepLocal removes, at at, the copies other Nodes hold of provider id,
// which this Node keeps local, if it still does.
func (a *App) keepLocal(tx state.Tx, id string, at int64) error {
	p, err := loadProvider(tx, id)
	if isNotFound(err) || err == nil && !p.GetLocal() {
		return nil
	}
	if err != nil {
		return err
	}
	if r, err := loadRemoved(tx, id); err != nil || r != nil && r.GetAtMs() >= at {
		return err
	}
	if err := putRemoved(tx, id, at); err != nil {
		return err
	}
	signal(a.providersChanged)
	return nil
}

// pruneRemoved forgets removals older than keepRemoved, and the oldest
// beyond maxRemoved.
func (a *App) pruneRemoved(ctx context.Context) error {
	_, removed, err := a.sharedProviders(ctx)
	if err != nil {
		return err
	}
	slices.SortFunc(removed, func(x, y *apppb.ProviderRemoved) int { return cmp.Compare(y.GetAtMs(), x.GetAtMs()) })
	cutoff := time.Now().Add(-keepRemoved).UnixMilli()
	var drop []string
	for i, r := range removed {
		if i >= maxRemoved || r.GetAtMs() < cutoff {
			drop = append(drop, r.GetId())
		}
	}
	if len(drop) == 0 {
		return nil
	}
	return a.srv.Update(ctx, func(tx state.Tx) error {
		for _, id := range drop {
			if err := tx.Delete(providerRemoved, id); err != nil {
				return err
			}
		}
		return nil
	})
}

func mustMarshal(m proto.Message) []byte {
	b, _ := proto.Marshal(m)
	return b
}
