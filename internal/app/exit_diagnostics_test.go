package app

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"github.com/Bowl42/vandra/internal/bridge"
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
	case "seed":
		_, err := by.Seed(ctx)
		if err != nil {
			e.seen <- err.Error()
		} else {
			e.seen <- "seed unexpectedly succeeded"
		}
		return err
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
// own seed failure never cross either way.
func TestExitDiagnosticSecretsStayOffWireAndLogs(t *testing.T) {
	for _, mode := range []string{"seed", "error", "rejection", "event", "usage"} {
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
			err := exchangeBridge(f.ctx, cl, nil, &apppb.EngineOpen{Agent: "gate", Session: "opaque-session"}, callerAnswers{seed: func(context.Context) (*apppb.BridgeSeed, error) { return nil, errors.New(exitDiagnosticSecret) }}, &apppb.BridgeTurn{}, func(event *apppb.BridgeEvent) error {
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
			if mode == "seed" {
				if err == nil || !strings.Contains(err.Error(), exitDiagnosticSecret) {
					t.Fatal("seed source did not fail locally")
				}
				select {
				case message := <-engine.seen:
					if strings.Contains(message, exitDiagnosticSecret) {
						t.Fatal("caller seed error reached host")
					}
				case <-f.ctx.Done():
					t.Fatal("host did not observe seed failure")
				}
			} else if err != nil && strings.Contains(err.Error(), exitDiagnosticSecret) {
				t.Fatal("engine error secret crossed wire")
			}
			if mode == "usage" && !usageSeen {
				t.Fatal("usage allowance untested")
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

// Inspect the decrypted seed frame before protobuf decoding, so a malformed
// frame cannot hide a sentinel behind a generic decoder error.
func TestExitSeedErrorWritesNoDiagnosticFrame(t *testing.T) {
	f := exitHost(t)
	kp, share, _ := f.redeem(t)
	captured := make(chan []byte, 1)
	server, err := state.Open(f.ctx, state.Options{Store: memStore()})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = server.Close() }()
	if err := server.HandleChannel(bridgeChannel, func(ctx context.Context, _ keywire.Peer, _ []byte, ch state.Channel) error {
		if _, err := bridge.ReadChunked(ctx, ch, maxBridgeBody); err != nil {
			return err
		}
		request, _ := proto.Marshal(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Seed{Seed: true}})
		if err := bridge.WriteChunked(ctx, ch, request); err != nil {
			return err
		}
		b, err := ch.Recv(ctx)
		captured <- b
		return err
	}, state.Guests); err != nil {
		t.Fatal(err)
	}
	network, err := keywire.New(keywire.Config{Domain: Domain, App: "vandra", Network: f.pair.network, Keypair: f.pair.k1, Signer: f.pair.s1, Roster: f.pair.roster, Guests: f.host, AnonymousGuestsOnly: true, Extensions: []keywire.Extension{server.Extension()}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = network.Close() }()
	httpServer := httptest.NewServer(network)
	defer httpServer.Close()
	offer := proto.CloneOf(f.offer)
	offer.Endpoints = []string{httpServer.URL}
	offer.Relays = nil
	connection, err := dialExit(f.ctx, offer, kp, share, nil, exitTestAddresses(t, httpServer.URL))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = connection.Close() }()
	client, err := state.NewClient(connection, state.ClientOptions{})
	if err != nil {
		t.Fatal(err)
	}
	err = exchangeBridge(f.ctx, client, nil, &apppb.EngineOpen{Agent: "gate", Session: "opaque-session"}, callerAnswers{seed: func(context.Context) (*apppb.BridgeSeed, error) { return nil, errors.New(exitDiagnosticSecret) }}, &apppb.BridgeTurn{}, func(*apppb.BridgeEvent) error { return nil }, func(err error) error { return err })
	if err == nil || !strings.Contains(err.Error(), exitDiagnosticSecret) {
		t.Fatal("seed failure did not stay local")
	}
	select {
	case frame := <-captured:
		if len(frame) != 0 {
			t.Fatal("caller transmitted a seed-error frame")
		}
	case <-f.ctx.Done():
		t.Fatal("seed stream did not end")
	}
}
