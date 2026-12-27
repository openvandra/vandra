package app

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/exit"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

const exitDiagnosticSecret = "synthetic-exit-diagnostic-secret-sentinel"

type diagnosticExitEngine struct {
	*caller
	mode string
	seen chan string
}

func (e *diagnosticExitEngine) Serve(ctx context.Context, by BridgeCaller, _ *Provider, _ *apppb.BridgeTurn, send func(*apppb.BridgeEvent) error) error {
	switch e.mode {
	case "error":
		return errors.New(exitDiagnosticSecret)
	case "rejection":
		return &state.Rejection{Code: "failed", Message: exitDiagnosticSecret}
	case "event":
		return send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Error{Error: &apppb.BridgeError{Kind: apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_FAILED, Message: exitDiagnosticSecret, ResetMs: 123}}})
	case "usage":
		usage := &apppb.BridgeUsage{Input: 5, Output: 7}
		unknown := protowire.AppendString(protowire.AppendTag(nil, 99, protowire.BytesType), exitDiagnosticSecret)
		usage.ProtoReflect().SetUnknown(unknown)
		event := &apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Usage{Usage: usage}}
		event.ProtoReflect().SetUnknown(unknown)
		if err := send(event); err != nil {
			return err
		}
	}
	return send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Stop{Stop: &apppb.BridgeStop{Reason: apppb.BridgeStopReason_BRIDGE_STOP_REASON_END}}})
}

// With the lender hiding its engines' errors, nothing of an engine's own
// words reaches a borrower; usage's undeclared fields and the borrower's
// own errors never cross.
func TestExitDiagnosticSecretsStayOffWireAndLogs(t *testing.T) {
	for _, mode := range []string{"error", "rejection", "event", "usage"} {
		t.Run(mode, func(t *testing.T) {
			var logs exitLogCapture
			previous := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
			defer slog.SetDefault(previous)
			f := exitHost(t)
			f.host.current.Load().SetHideEngineErrors(true)
			engine := &diagnosticExitEngine{f.app.agent("gate").(*caller), mode, make(chan string, 1)}
			f.app.gens.register(Offered{ID: "gate", Name: "Synthetic diagnostic engine", Agent: engine}, "")
			kp, share, _ := f.redeem(t)
			cl := f.client(t, kp, share)
			usageSeen := false
			err := exchangeBridge(f.ctx, cl, nil, &apppb.EngineOpen{Agent: "gate", Session: "opaque-session"}, &apppb.BridgeTurn{}, func(event *apppb.BridgeEvent) error {
				b, err := proto.Marshal(event)
				if err != nil {
					return err
				}
				if bytes.Contains(b, []byte(exitDiagnosticSecret)) {
					t.Error("engine diagnostic secret crossed wire")
				}
				if failure := event.GetError(); failure != nil && (failure.Kind != apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_FAILED || failure.ResetMs != 123) {
					t.Error("lost declared error metadata")
				}
				if u := event.GetUsage(); u != nil {
					usageSeen = true
					if u.Input != 5 || u.Output != 7 {
						t.Error("lost numeric usage")
					}
				}
				return nil
			}, func(err error) error { return err })
			// The terminal event can reach the borrower before accounting finishes.
			f.host.current.Load().StopTurns()
			if err != nil && strings.Contains(err.Error(), exitDiagnosticSecret) {
				t.Fatal("engine error secret crossed wire")
			}
			if mode == "usage" {
				if !usageSeen {
					t.Fatal("usage allowance untested")
				}
				disk, err := exit.OpenHost(f.hostDir)
				if err != nil {
					t.Fatal(err)
				}
				if g := disk.Grants(); len(g) != 1 || g[0].Turns != 1 || g[0].InputTokens != 5 || g[0].OutputTokens != 7 {
					t.Fatal("reported usage was not persisted on shutdown")
				}
			}
			if logs.leaked(exitDiagnosticSecret) {
				t.Fatal("diagnostic secret logged")
			}
			// Include the durable audit log, not just the process logger.
			if err := f.app.eachEntity(f.ctx, audit, func(b []byte) {
				if bytes.Contains(b, []byte(exitDiagnosticSecret)) {
					t.Error("diagnostic secret reached audit log")
				}
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}
