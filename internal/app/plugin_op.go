package app

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"strings"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/plugin"
	"github.com/openvandra/vandra/internal/app/internal/registrar"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func (a *App) pluginOp(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	m, err := decodePlugin[apppb.ReadPluginOp](args)
	if err != nil {
		return nil, err
	}
	t, token := tokenFrom(ctx, peer)
	narrow := token && !a.wholeNode(t.GetScope())
	if len(m.CommandId) > 0 || narrow {
		if m.Ack || m.Principal != "" || m.Node != "" && m.Node != a.selfID() {
			return nil, forbidden()
		}
		key := state.CommandKey{Peer: peer.Key}
		switch {
		case len(m.CommandId) == 16 && m.Op == "":
			key.ID = [16]byte(m.CommandId)
		case len(m.CommandId) == 0 && ValidOp(m.Op):
			key.ID = tokenCommandID(t.GetId(), m.Op)
		default:
			return nil, invalid("specify one valid operation or command id")
		}
		return a.localPluginOutcome(ctx, m, key, true)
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
			m.Node = uri.ID(owner).String()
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
	if len(forward.Device) != len(keywire.Key{}) || !ValidOp(forward.Request.GetOp()) || forward.Request.GetNode() != a.selfID() || a.Devices == nil {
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
		if caller.Device == nil || !caller.Device.Member || caller.Device.Temporary || len(m.Principal) > registrar.MaxOp {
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
		if other && result.Status != registrar.Unknown {
			return nil, forbidden()
		}
		if other && !m.Ack {
			record := plugin.Record{By: caller.String(), Instance: entry.Target}
			if err := record.Generation.UnmarshalText([]byte(entry.Generation)); err != nil {
				return nil, err
			}
			event, err := record.Event()
			if err != nil {
				return nil, err
			}
			event.Kind = apppb.AuditKind_AUDIT_KIND_PLUGIN_OPERATION
			event.Plugin.Method, event.Plugin.Op, event.Plugin.Principal = pluginOpQuery, op, principal
			event.Plugin.Status, event.Plugin.Call = result.Status, result.Call
			if err := a.srv.Update(ctx, func(tx state.Tx) error { return a.auditEvent(tx, event) }); err != nil {
				return nil, err
			}
		}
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
	return a.localPluginOutcome(ctx, m, key, false)
}

func (a *App) localPluginOutcome(ctx context.Context, m *apppb.ReadPluginOp, key state.CommandKey, configOnly bool) ([]byte, error) {
	if a.CommandResult == nil {
		return nil, &state.Rejection{Code: "unavailable", Message: "command results unavailable"}
	}
	o, b, ok, err := a.CommandResult(ctx, key)
	if err != nil {
		return nil, err
	}
	if !ok || !strings.HasPrefix(o.Name, "plugin.") || configOnly && o.Name != pluginConfigure ||
		m.Node != "" && o.Name != pluginRestart && o.Name != pluginRetry && o.Name != pluginConfigure {
		return nil, &state.Rejection{Code: "not_found", Message: "no retained local plugin outcome for this op"}
	}
	if o.Name == pluginConfigure && !o.Rejected {
		var result apppb.ConfiguredPlugin
		if err := proto.Unmarshal(b, &result); err != nil {
			return nil, err
		}
		// This is a receipt, not a replay of old settings. Fetch values
		// again through plugin.info under the current access checks.
		result.Current = nil
		b = mustMarshal(&result)
	}
	if len(b) > 1024 {
		b = nil
	}
	out := &apppb.PluginOutcome{Op: m.Op, Method: o.Name, Status: "accepted", Result: b}
	if o.Rejected {
		out.Status = "rejected"
		out.Code = o.Code
	}
	return proto.Marshal(out)
}
