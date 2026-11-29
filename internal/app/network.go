package app

import (
	"context"
	"errors"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

var ErrNetworkUnavailable = errors.New("app: this Node is not a Network owner")

// Network manages the Network's owner-signed name.
type Network interface {
	RenameNetwork(string) error
}

type networkRename struct{ a *App }

func (h networkRename) Query(_ context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	var q apppb.RenameNetwork
	if proto.Unmarshal(args, &q) != nil {
		return nil, invalid("malformed network.rename query")
	}
	if !keywire.ValidName(q.Name) {
		return nil, invalid("Network name must be 1 to 64 bytes of UTF-8 without control characters")
	}
	if h.a.Network == nil {
		return nil, &state.Rejection{Code: "unavailable", Message: ErrNetworkUnavailable.Error()}
	}
	err := h.a.Network.RenameNetwork(q.Name)
	if errors.Is(err, ErrNetworkUnavailable) {
		return nil, &state.Rejection{Code: "unavailable", Message: err.Error()}
	}
	return nil, err
}
