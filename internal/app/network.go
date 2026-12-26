package app

import (
	"context"
	"errors"
	"fmt"
	"strings"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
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

func (a *App) renameNode(_ context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	var q apppb.RenameNode
	if proto.Unmarshal(args, &q) != nil {
		return nil, invalid("malformed node.rename command")
	}
	name := strings.TrimSpace(q.Name)
	if !keywire.ValidName(name) {
		return nil, invalid("machine name must be 1 to 64 bytes of UTF-8 without control characters")
	}
	if len(name) > len(".local") && strings.HasSuffix(strings.ToLower(name), ".local") {
		return nil, invalid("omit the .local suffix from the machine name")
	}
	err := ErrNetworkUnavailable
	if a.RenameNode != nil {
		err = a.RenameNode(name)
	}
	if errors.Is(err, ErrNetworkUnavailable) {
		return nil, fmt.Errorf("rename machine: %w: %w", err, &state.Rejection{Code: "unavailable", Message: ErrNetworkUnavailable.Error()})
	}
	return nil, err
}
