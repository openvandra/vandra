package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/plugin"
	"github.com/openvandra/vandra/internal/app/internal/registrar"
	"github.com/openvandra/vandra/internal/apppb"
)

func operationEvent(row []byte) (*apppb.AuditEvent, error) {
	entry, err := registrar.OperationRow(row)
	if err != nil || entry.Method == "" {
		return nil, err
	}
	record := plugin.Record{By: entry.Actor, Instance: entry.Key}
	if err := record.Generation.UnmarshalText([]byte(entry.Generation)); err != nil {
		return nil, err
	}
	event, err := record.Event()
	if err != nil {
		return nil, err
	}
	event.Kind = apppb.AuditKind_AUDIT_KIND_PLUGIN_OPERATION
	event.Plugin.Op, event.Plugin.Principal = entry.Op, entry.Principal
	event.Plugin.Method, event.Plugin.Digest = entry.Method, entry.Digest
	event.Plugin.Status, event.Plugin.Call = entry.Result.Status, entry.Result.Call
	return event, nil
}

func (a *App) controlOperation(handle state.UnlockedHandler) state.UnlockedHandler {
	return func(ctx context.Context, call state.UnlockedCall) error {
		principal := a.pluginCaller(ctx, call.Peer).String()
		ctx = registrar.WithOperation(ctx, principal, hex.EncodeToString(call.ID[:]), call.Name, call.Payload)
		return handle(ctx, call)
	}
}

func (a *App) runPluginOperation(ctx context.Context, call state.UnlockedCall) error {
	ctx = withActor(WithoutTx(ctx), deviceActor(call.Peer))
	host, instance, err := a.runnable(ctx, call.Payload)
	if err != nil {
		return err
	}
	principal := a.pluginCaller(ctx, call.Peer).String()
	op := hex.EncodeToString(call.ID[:])
	command := registrar.Command{Kind: registrar.KindDispatch, Method: call.Name, Key: instance.ID, Generation: instance.Generation.String(), Call: rand.Text(), Value: call.Payload}
	intent, err := host.local.Write(ctx, registrar.Proposal{Principal: principal, Op: op, At: time.Now().UnixMilli(), Command: command})
	if err != nil {
		return pluginError(err)
	}
	if intent.Call == command.Call && intent.Status == registrar.Pending {
		outcome := registrar.Failed
		if call.Name == pluginRestart {
			host.stats.get(instance.ID).reset()
			a.pluginChanged(instance.ID)
			outcome = registrar.Done
		}
		finish := registrar.Command{Kind: registrar.KindComplete, Key: op, Generation: command.Generation, Call: intent.Call, IfRevision: intent.Revision, Outcome: outcome}
		if _, err := host.local.Write(context.WithoutCancel(ctx), registrar.Proposal{Principal: principal, Op: rand.Text(), At: time.Now().UnixMilli(), Command: finish}); err != nil {
			return pluginError(err)
		}
		intent.Status = outcome
	}
	switch intent.Status {
	case registrar.Done:
		return nil
	case registrar.Failed:
		if intent.Code == "acknowledged" {
			return &state.Rejection{Code: "failed_precondition", Message: "uncertain operation already acknowledged"}
		}
		return &state.Rejection{Code: "failed_precondition", Message: "nothing to retry"}
	default:
		return &state.Rejection{Code: intent.Status, Message: "check plugin.op for this operation"}
	}
}
