package exit

import (
	"context"
	"log/slog"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/bridge"
	"google.golang.org/protobuf/proto"
)

const exitProtectionEnabled = false

var protectionChanged = &state.Rejection{Code: "refused", Message: "protection changed"}
var storageUnavailable = &state.Rejection{Code: "refused", Message: "protected storage unavailable"}

func (h Server) attestation(engine bridge.Engine, p *bridge.Provider) *apppb.ExitAttestation {
	a := &apppb.ExitAttestation{Version: 1, Level: apppb.EngineProtection_ENGINE_PROTECTION_STANDARD}
	if h.Attest != nil {
		h.Attest(engine, a)
	}
	if p != nil {
		a.Provider = p.ID
	}
	if !exitProtectionEnabled {
		a.Level = apppb.EngineProtection_ENGINE_PROTECTION_STANDARD
	}
	return a
}

func (h Server) announce(ctx context.Context, ch state.Channel, open *apppb.EngineOpen, e bridge.Engine, p *bridge.Provider) (*apppb.ExitAttestation, error) {
	a := h.attestation(e, p)
	if open.RequireProtection == 0 {
		return a, nil
	}
	if open.AttestVersion < 1 {
		return nil, protectionChanged
	}
	b, err := proto.Marshal(a)
	if err != nil {
		return nil, err
	}
	if err = bridge.WriteChunked(ctx, ch, b); err != nil {
		return nil, err
	}
	// Without its protected storage the Exit takes no turn that asked
	// for protection, whatever level it could otherwise report.
	if a.PlaintextFallback {
		return nil, storageUnavailable
	}
	if !bridge.AllowsProtection(open.RequireProtection, a.Level) {
		return nil, protectionChanged
	}
	return a, nil
}

func decodeTurn(b []byte, agent string) (*apppb.BridgeTurn, error) {
	defer clear(b)
	turn := &apppb.BridgeTurn{}
	if err := proto.Unmarshal(b, turn); err != nil {
		clear(turn.SealKey)
		return nil, &state.Rejection{Code: "invalid", Message: "malformed turn"}
	}
	if len(turn.SealKey) != 0 {
		switch {
		case len(turn.SealKey) != 32:
			slog.Info("seal key ignored", "reason", "length")
		case agent != "claude":
			slog.Info("seal key ignored", "reason", "engine")
		default:
			return turn, nil
		}
		clear(turn.SealKey)
		turn.SealKey = nil
	}
	return turn, nil
}
