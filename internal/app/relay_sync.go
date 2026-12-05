package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"maps"
	"regexp"
	"slices"
	"time"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// The Nodes of a Network register at the same relays. Each asks the others
// for the list they hold, at start, every few minutes and when told of a
// change, and takes it if newer; the last change wins.
const (
	sharedRelaysQuery  = "relays.shared"
	relaysChangedQuery = "relays.changed"
	// maxRelaySkew bounds how far ahead of this Node's clock another Node's
	// change may be, so that no list can win for good.
	maxRelaySkew = 24 * time.Hour
)

func sharedRelaysRecord(s SharedRelays) *apppb.SharedRelays {
	out := &apppb.SharedRelays{ChangedMs: s.ChangedMs}
	for _, url := range s.URLs {
		out.Relays = append(out.Relays, &apppb.SharedRelay{Url: url, Source: relaySourceRecord(s.Cloudflare, url)})
	}
	return out
}

func relaySourceRecord(cloudflare map[string]CloudflareSource, url string) *apppb.RelaySource {
	c, ok := cloudflare[url]
	if !ok {
		return &apppb.RelaySource{Kind: apppb.RelaySourceKind_RELAY_SOURCE_KIND_MANUAL}
	}
	return &apppb.RelaySource{Kind: apppb.RelaySourceKind_RELAY_SOURCE_KIND_CLOUDFLARE,
		Cloudflare: &apppb.CloudflareSource{Account: c.Account, Script: c.Script, Networks: c.Networks}}
}

var (
	cloudflareAccount = regexp.MustCompile(`^[0-9a-f]{32}$`)
	cloudflareScript  = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
)

func readRelaySource(m *apppb.RelaySource) (CloudflareSource, bool, error) {
	switch m.GetKind() {
	case apppb.RelaySourceKind_RELAY_SOURCE_KIND_MANUAL:
		if m.GetCloudflare() != nil {
			return CloudflareSource{}, false, invalid("a relay added by hand names a Worker")
		}
		return CloudflareSource{}, false, nil
	case apppb.RelaySourceKind_RELAY_SOURCE_KIND_CLOUDFLARE:
		c := m.GetCloudflare()
		if !cloudflareAccount.MatchString(c.GetAccount()) || !cloudflareScript.MatchString(c.GetScript()) {
			return CloudflareSource{}, false, invalid("malformed Cloudflare relay")
		}
		return CloudflareSource{Account: c.GetAccount(), Script: c.GetScript(), Networks: c.GetNetworks()}, true, nil
	}
	return CloudflareSource{}, false, invalid("unknown relay source")
}

// relaysSum sums a list's relays, so that two Nodes holding the same agree
// on it. An empty list sums to nothing, so that any list wins a tie with it:
// a Node that never had relays does not clear another's.
func relaysSum(s SharedRelays) []byte {
	if len(s.URLs) == 0 {
		return nil
	}
	b, _ := proto.MarshalOptions{Deterministic: true}.Marshal(sharedRelaysRecord(SharedRelays{URLs: s.URLs, Cloudflare: s.Cloudflare}))
	sum := sha256.Sum256(b)
	return sum[:16]
}

// relaysNewer tells whether list x replaces y.
func relaysNewer(x, y SharedRelays) bool {
	if x.ChangedMs != y.ChangedMs {
		return x.ChangedMs > y.ChangedMs
	}
	// A downgraded Node publishes only a bootstrap prefix at the same revision.
	// Length before hash keeps the complete list and gives ties a total order.
	if len(x.URLs) != len(y.URLs) {
		return len(x.URLs) > len(y.URLs)
	}
	// So does an older Node, which keeps no other Networks of a Worker.
	if a, b := workerNetworkCount(x), workerNetworkCount(y); a != b {
		return a > b
	}
	return bytes.Compare(relaysSum(x), relaysSum(y)) > 0
}

func workerNetworkCount(r SharedRelays) int {
	n := 0
	for _, c := range r.Cloudflare {
		n += len(c.Networks)
	}
	return n
}

func sameRelays(x, y SharedRelays) bool {
	return x.ChangedMs == y.ChangedMs && slices.Equal(x.URLs, y.URLs) && maps.EqualFunc(x.Cloudflare, y.Cloudflare, CloudflareSource.equal)
}

// readSharedRelays reads the list another Node sent, within the bounds a
// device's change has.
func readSharedRelays(b []byte, now time.Time) (SharedRelays, error) {
	m := &apppb.SharedRelays{}
	if proto.Unmarshal(b, m) != nil {
		return SharedRelays{}, invalid("malformed relay list")
	}
	if m.GetChangedMs() < 0 || m.GetChangedMs() > now.Add(maxRelaySkew).UnixMilli() {
		return SharedRelays{}, invalid("relay list changed at an impossible time")
	}
	if len(m.GetRelays()) > MaxRelays {
		return SharedRelays{}, invalid("at most 256 relay URLs are allowed")
	}
	s := SharedRelays{ChangedMs: m.GetChangedMs()}
	for _, r := range m.GetRelays() {
		c, ok, err := readRelaySource(r.GetSource())
		if err != nil {
			return SharedRelays{}, err
		}
		if ok {
			if s.Cloudflare == nil {
				s.Cloudflare = map[string]CloudflareSource{}
			}
			s.Cloudflare[r.GetUrl()] = c
		}
		s.URLs = append(s.URLs, r.GetUrl())
	}
	if err := CheckWorkerNetworks(s.Cloudflare); err != nil {
		return SharedRelays{}, invalid(err.Error())
	}
	return s, boundRelays(s.URLs)
}

// changeRelays replaces the Network's list as a device asks. A URL already
// on it keeps its source, so that no device can make a relay added by hand
// pass for a Worker, nor a Worker for one added by hand.
func (a *App) changeRelays(urls []string) (RelaysInfo, error) {
	return a.editRelays(func(held SharedRelays) (SharedRelays, bool, error) {
		next := SharedRelays{URLs: urls}
		for _, url := range urls {
			if c, ok := held.Cloudflare[url]; ok {
				if next.Cloudflare == nil {
					next.Cloudflare = map[string]CloudflareSource{}
				}
				next.Cloudflare[url] = c
			}
		}
		return next, true, nil
	})
}

// editRelays replaces the Network's list with what edit makes of it, if
// edit says it changed: as changed now, or just after the list it replaces
// if this Node's clock is behind.
func (a *App) editRelays(edit func(SharedRelays) (SharedRelays, bool, error)) (RelaysInfo, error) {
	a.relaysMu.Lock()
	defer a.relaysMu.Unlock()
	held, err := a.Relays.SharedRelays()
	if err != nil {
		return a.Relays.RelaysInfo(), err
	}
	next, changed, err := edit(held)
	if err != nil || !changed {
		return a.Relays.RelaysInfo(), err
	}
	next.ChangedMs = max(time.Now().UnixMilli(), held.ChangedMs+1)
	info, err := a.Relays.SetRelays(next)
	if err == nil {
		signal(a.relaysChanged)
		a.workerNetworksMoved(held, next)
	}
	return info, err
}

// takeRelays keeps another Node's list in place of this Node's, if newer.
func (a *App) takeRelays(theirs SharedRelays) error {
	a.relaysMu.Lock()
	defer a.relaysMu.Unlock()
	held, err := a.Relays.SharedRelays()
	if err != nil || !relaysNewer(theirs, held) {
		return err
	}
	if _, err := a.Relays.SetRelays(theirs); err != nil {
		return err
	}
	if now, err := a.Relays.SharedRelays(); err == nil && !sameRelays(now, held) {
		signal(a.relaysChanged)
		a.workerNetworksMoved(held, now)
	}
	return nil
}

type relaysSharer struct{ a *App }

func (q relaysSharer) Query(_ context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	if !q.a.networkNode(peer) {
		return nil, &state.Rejection{Code: "forbidden", Message: "only the Network's Nodes share relays"}
	}
	if proto.Unmarshal(args, &apppb.GetSharedRelays{}) != nil {
		return nil, invalid("malformed query")
	}
	if q.a.Relays == nil {
		return nil, &state.Rejection{Code: "unavailable", Message: "this Node manages no relay settings"}
	}
	s, err := q.a.Relays.SharedRelays()
	if err != nil {
		return nil, &state.Rejection{Code: "unavailable", Message: err.Error()}
	}
	return proto.Marshal(sharedRelaysRecord(s))
}

type relaysTold struct{ a *App }

func (q relaysTold) Query(_ context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	if !q.a.networkNode(peer) {
		return nil, &state.Rejection{Code: "forbidden", Message: "only the Network's Nodes share relays"}
	}
	if proto.Unmarshal(args, &apppb.RelaysChanged{}) != nil {
		return nil, invalid("malformed query")
	}
	signal(q.a.relaysPull)
	return nil, nil
}

// relaySyncLoop takes the other Nodes' list at start, every few minutes
// and when one says it changed, and tells them when this Node's changes.
// A Node with relays of its own takes no part.
func (a *App) relaySyncLoop(ctx context.Context) {
	if a.Relays == nil || a.Nodes == nil {
		return
	}
	if _, err := a.Relays.SharedRelays(); err != nil {
		return
	}
	tick := time.NewTicker(syncEvery)
	defer tick.Stop()
	a.pullAllRelays(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			a.pullAllRelays(ctx)
		case <-a.relaysPull:
			a.pullAllRelays(ctx)
		case <-a.relaysChanged:
			a.eachOtherNode(ctx, func(ctx context.Context, cl *state.Client) {
				_, _ = cl.Query(ctx, relaysChangedQuery, nil)
			})
		}
	}
}

func (a *App) pullAllRelays(ctx context.Context) {
	a.eachOtherNode(ctx, func(ctx context.Context, cl *state.Client) {
		b, err := cl.Query(ctx, sharedRelaysQuery, nil)
		if err != nil {
			return
		}
		if theirs, err := readSharedRelays(b, time.Now()); err == nil {
			_ = a.takeRelays(theirs)
		}
	})
}
