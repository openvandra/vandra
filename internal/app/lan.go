package app

import (
	"context"
	"errors"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	maxLANURLs = 64
	maxLANURL  = 256
	maxLANText = 4 << 10
)

// ErrLANFixed says serving the local network was set when the Node started.
var ErrLANFixed = errors.New("app: serving the local network was set when the Node started")

// ErrLANAPIFixed says answering the API over plain HTTP from the local
// network was set when the Node started.
var ErrLANAPIFixed = errors.New("app: answering the API over plain HTTP was set when the Node started")

// LAN is whether the Node serves devices on its local network over plain
// HTTP, which clients see in the "lan" collection and change with the
// "lan.set" query.
type LAN interface {
	// SetLAN turns it on or off. A setting that cannot take effect is
	// refused with an error saying why, and nothing changes; ErrLANFixed,
	// wrapped or not, when it was set at startup.
	SetLAN(enabled bool) (LANInfo, error)
	// SetLANAPI turns answering the API over plain HTTP from private and
	// link-local addresses on or off; ErrLANAPIFixed when it was set at
	// startup.
	SetLANAPI(enabled bool) (LANInfo, error)
	// LANAPI says whether it is on now.
	LANAPI() bool
}

// LANInfo is how the Node serves its local network, as SetLANInfo publishes
// it.
type LANInfo struct {
	Enabled, Fixed bool
	URLs           []string
	Error          string
	// API and APIFixed are whether the API answers plain HTTP from the
	// local network, and whether that was set at startup.
	API, APIFixed bool
}

// SetLANInfo replaces the "lan" collection's row with info.
func (a *App) SetLANInfo(ctx context.Context, info LANInfo) error {
	if len(info.URLs) > maxLANURLs {
		return errors.New("LAN must have at most 64 URLs")
	}
	for _, url := range info.URLs {
		if len(url) > maxLANURL {
			return errors.New("LAN URL must be at most 256 bytes")
		}
	}
	return a.update(ctx, func(tx state.Tx) error {
		b, err := proto.Marshal(lanRow(info))
		if err != nil {
			return err
		}
		return tx.Put(lanName, "lan", b)
	})
}

func lanRow(info LANInfo) *apppb.Lan {
	return &apppb.Lan{
		Enabled: info.Enabled, Fixed: info.Fixed, Urls: info.URLs,
		Error: truncate(info.Error, maxLANText), Api: info.API, ApiFixed: info.APIFixed,
	}
}
