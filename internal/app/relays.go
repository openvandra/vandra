package app

import (
	"context"
	"errors"
	"slices"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

var ErrRelaysFixed = errors.New("app: relay settings were given when the Node started")

// MaxRelays is the transport bound for a Network relay list.
const MaxRelays = keywire.MaxRelays

type RelaysInfo struct {
	URLs []string
	// Cloudflare are the Workers among URLs, by URL; the rest were added
	// by hand.
	Cloudflare map[string]CloudflareSource
	Fixed      bool
	States     []keywire.RelayState
}

// SharedRelays is the Network's relay list as a Node holds it, in dialing
// order, and when a device last changed it: 0 if none did yet.
type SharedRelays struct {
	URLs []string
	// Cloudflare are the Workers among URLs, by URL.
	Cloudflare map[string]CloudflareSource
	ChangedMs  int64
}

// CloudflareSource is a relay Worker in a Cloudflare account, and the
// other Networks it serves besides this one, as checked by
// CheckWorkerNetworks. Networks is replaced, never changed in place.
type CloudflareSource struct {
	Account  string
	Script   string
	Networks []string
}

func (c CloudflareSource) equal(d CloudflareSource) bool {
	return c.Account == d.Account && c.Script == d.Script && slices.Equal(c.Networks, d.Networks)
}

// Relays manages the Node's registrations with external relays: those of
// the Network's list, or the Node's own if fixed when it started.
type Relays interface {
	RelaysInfo() RelaysInfo
	// SharedRelays is the Network's list as this Node holds it, or
	// ErrRelaysFixed.
	SharedRelays() (SharedRelays, error)
	// SetRelays validates and keeps a list in place of this Node's, and
	// registers at its relays; or ErrRelaysFixed.
	SetRelays(SharedRelays) (RelaysInfo, error)
}

type relayQuery struct {
	a   *App
	set bool
}

func (h relayQuery) Query(_ context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	if h.a.Relays == nil {
		return nil, &state.Rejection{Code: "unavailable", Message: "this Node manages no relay settings"}
	}
	var info RelaysInfo
	if h.set {
		var q apppb.SetRelays
		if proto.Unmarshal(args, &q) != nil {
			return nil, invalid("malformed relays.set query")
		}
		if err := boundRelays(q.Urls); err != nil {
			return nil, err
		}
		var err error
		info, err = h.a.changeRelays(q.Urls)
		if errors.Is(err, ErrRelaysFixed) {
			return nil, &state.Rejection{Code: "unavailable", Message: err.Error()}
		}
		if err != nil {
			return nil, invalid(truncate(err.Error(), maxHTTPSText))
		}
	} else {
		var q apppb.GetRelays
		if proto.Unmarshal(args, &q) != nil {
			return nil, invalid("malformed relays query")
		}
		info = h.a.Relays.RelaysInfo()
	}
	return proto.Marshal(h.a.relaysRow(info))
}

func (a *App) relaysRow(info RelaysInfo) *apppb.Relays {
	row := &apppb.Relays{Urls: info.URLs, Fixed: info.Fixed, Cloudflare: a.cloudflareRow(), WorkersDevMisdirected: a.workersDevMisdirected(info)}
	for _, url := range info.URLs {
		row.Sources = append(row.Sources, relaySourceRecord(info.Cloudflare, url))
	}
	for _, state := range info.States {
		var since int64
		if !state.Since.IsZero() {
			since = state.Since.UnixMilli()
		}
		row.States = append(row.States, &apppb.RelayState{Url: state.URL, Connected: state.Connected, RttMs: uint32((state.RTT + time.Millisecond - 1).Milliseconds()), SinceMs: since, LastError: truncate(state.LastError, maxHTTPSText)})
	}
	return row
}

func boundRelays(urls []string) error {
	if len(urls) > MaxRelays {
		return invalid("at most 256 relay URLs are allowed")
	}
	for _, url := range urls {
		if len(url) > 120 {
			return invalid("relay URL must be at most 120 bytes")
		}
	}
	return nil
}
