package app

import (
	"context"
	"errors"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const lanQuery = "node.setLan"

// lanSetter answers the "lan.set" query.
type lanSetter struct{ a *App }

func (h lanSetter) Query(ctx context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	var q apppb.SetLan
	if err := proto.Unmarshal(args, &q); err != nil {
		return nil, invalid("malformed lan.set query")
	}
	if h.a.LAN == nil {
		return nil, &state.Rejection{Code: "unavailable", Message: "this Node manages no LAN settings"}
	}
	info, err := h.a.LAN.SetLAN(q.GetEnabled())
	if errors.Is(err, ErrLANFixed) {
		return nil, &state.Rejection{Code: "unavailable", Message: err.Error()}
	}
	if err != nil {
		return nil, invalid(truncate(err.Error(), maxLANText))
	}
	if h.a.srv != nil {
		if err := h.a.SetLANInfo(ctx, info); err != nil {
			return nil, err
		}
	}
	return proto.Marshal(lanRow(info))
}

const lanAPIQuery = "node.setLanApi"

// lanAPISetter answers the "node.setLanApi" command.
type lanAPISetter struct{ a *App }

func (h lanAPISetter) Query(ctx context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	var q apppb.SetLanApi
	if err := proto.Unmarshal(args, &q); err != nil {
		return nil, invalid("malformed node.setLanApi command")
	}
	if h.a.LAN == nil {
		return nil, &state.Rejection{Code: "unavailable", Message: "this Node manages no LAN settings"}
	}
	info, err := h.a.LAN.SetLANAPI(q.GetEnabled())
	if errors.Is(err, ErrLANAPIFixed) {
		return nil, &state.Rejection{Code: "unavailable", Message: err.Error()}
	}
	if err != nil {
		return nil, invalid(truncate(err.Error(), maxLANText))
	}
	if h.a.srv != nil {
		if err := h.a.SetLANInfo(ctx, info); err != nil {
			return nil, err
		}
	}
	return proto.Marshal(lanRow(info))
}
