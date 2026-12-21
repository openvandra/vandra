package app

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"strings"
	"time"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/registrar"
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
	if m.Node != "" && m.Node != a.selfID() {
		if _, token := tokenFrom(ctx, peer); token {
			return nil, forbidden()
		}
		owner, err := a.tokenNode(nil, m.Node)
		if err != nil {
			return nil, err
		}
		if !a.isSelf(owner) {
			if !a.inNetwork(owner) {
				return nil, forbidden()
			}
			client, err := a.Nodes.Client(ctx, owner)
			if err != nil {
				return nil, pluginError(registrar.ErrUnavailable)
			}
			return client.Query(ctx, "plugin.forwardOp", mustMarshal(&apppb.ForwardPluginOp{Device: peer.Key[:], Request: m}))
		}
	}
	return a.readOperation(ctx, peer, m)
}

func (a *App) forwardPluginOp(ctx context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	forward, err := decodePlugin[apppb.ForwardPluginOp](args)
	if err != nil {
		return nil, err
	}
	if len(forward.Device) != len(keywire.Key{}) || !ValidOp(forward.Request.GetOp()) || a.Devices == nil {
		return nil, forbidden()
	}
	device := keywire.Peer{Key: keywire.Key(forward.Device), Role: keywire.RoleMember}
	if !a.pairedForGood(device) {
		return nil, forbidden()
	}
	return a.readOperation(ctx, device, forward.Request)
}

func (a *App) readOperation(ctx context.Context, peer keywire.Peer, m *apppb.ReadPluginOp) ([]byte, error) {
	caller := a.pluginCaller(ctx, peer)
	principal := caller.String()
	other := m.Principal != "" && m.Principal != principal
	if other {
		if !m.Ack || caller.Device == nil || caller.Device.Temporary || len(m.Principal) > registrar.MaxOp {
			return nil, forbidden()
		}
		principal = m.Principal
	}
	key := state.CommandKey{Peer: peer.Key, ID: localCommandID(WithOp(ctx, m.Op))}
	if token, ok := strings.CutPrefix(principal, "token:"); ok {
		key.ID = tokenCommandID(token, m.Op)
	}
	host, err := a.pluginsLoaded()
	if err != nil {
		return nil, err
	}
	ledger := host.reg
	if m.Node != "" {
		ledger = host.local
	}
	op := hex.EncodeToString(key.ID[:])
	now := time.Now().UnixMilli()
	entry, found, err := ledger.Lookup(ctx, principal, op, now)
	if err != nil {
		return nil, pluginError(err)
	}
	if found {
		result := entry.Result
		if m.Ack && result.Code != "acknowledged" {
			if result.Status != registrar.Unknown {
				return nil, invalid("only unknown outcomes can be acknowledged")
			}
			ack := registrar.Command{Kind: registrar.KindAck, Actor: caller.String(), Key: op, IfRevision: result.Revision, Generation: entry.Generation}
			if _, err := ledger.Write(ctx, registrar.Proposal{Op: rand.Text(), Principal: principal, At: now, Command: ack}); err != nil {
				return nil, pluginError(err)
			}
			result.Status, result.Code = registrar.Failed, "acknowledged"
		}
		data, err := base64.StdEncoding.DecodeString(result.Data)
		if err != nil {
			return nil, err
		}
		return proto.Marshal(&apppb.PluginOutcome{Op: m.Op, Method: entry.Method, Status: result.Status, Code: result.Code, Call: result.Call, Result: data})
	}
	if m.Ack || other {
		return nil, &state.Rejection{Code: "not_found", Message: "no retained operation"}
	}
	if a.CommandResult == nil {
		return nil, &state.Rejection{Code: "unavailable", Message: "command results unavailable"}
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
