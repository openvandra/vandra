package app

import (
	"context"
	"strings"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func (a *App) pluginOp(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	m, err := decodePlugin[apppb.ReadPluginOp](args)
	if err != nil {
		return nil, err
	}
	if !ValidOp(m.Op) {
		return nil, invalid("invalid op")
	}
	if m.Principal != "" && m.Principal != a.pluginCaller(ctx, peer).String() {
		return nil, forbidden()
	}
	if m.Ack || m.Node != "" && m.Node != a.selfID() {
		return nil, &state.Rejection{Code: "unavailable", Message: "acknowledgement and remote lookup require the authoritative plugin ledger"}
	}
	if a.CommandResult == nil {
		return nil, &state.Rejection{Code: "unavailable", Message: "command results unavailable"}
	}
	key := state.CommandKey{Peer: peer.Key, ID: localCommandID(WithOp(ctx, m.Op))}
	if t, ok := tokenFrom(ctx, peer); ok {
		key.ID = tokenCommandID(t.GetId(), m.Op)
	}
	o, b, ok, err := a.CommandResult(ctx, key)
	if err != nil {
		return nil, err
	}
	if !ok || !strings.HasPrefix(o.Name, "plugin.") {
		return nil, &state.Rejection{Code: "not_found", Message: "no retained local plugin outcome for this op"}
	}
	out := &apppb.PluginOutcome{Op: m.Op, Method: o.Name, Status: "accepted", Result: b}
	if o.Rejected {
		out.Status = "rejected"
		out.Code = o.Code
	}
	return proto.Marshal(out)
}
