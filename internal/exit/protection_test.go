package exit

import (
	"bytes"
	"context"
	"testing"

	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/bridge"
	"google.golang.org/protobuf/proto"
)

type attestChannel struct{ recordChannel }

func (c *attestChannel) Send(_ context.Context, b []byte) error {
	c.request = bytes.Clone(b)
	return nil
}

func TestAttestationGateAndReplay(t *testing.T) {
	ch := &attestChannel{}
	h := Server{Attest: func(_ bridge.Engine, a *apppb.ExitAttestation) {
		a.Level = apppb.EngineProtection_ENGINE_PROTECTION_AT_REST_SEALED
	}}
	open := &apppb.EngineOpen{}
	if _, err := h.announce(t.Context(), ch, open, nil, nil); err != nil || ch.request != nil {
		t.Fatal("unexpected handshake")
	}
	open.RequireProtection = apppb.ProtectionRequirement_PROTECTION_REQUIREMENT_EPHEMERAL_OK
	open.AttestVersion = 1
	if _, err := h.announce(t.Context(), ch, open, nil, nil); err == nil && !exitProtectionEnabled {
		t.Fatal("gate bypassed")
	}
	b, err := bridge.ReadChunked(t.Context(), ch, 4096)
	var a apppb.ExitAttestation
	if err != nil || proto.Unmarshal(b, &a) != nil || a.Version != 1 || (!exitProtectionEnabled && a.Level != apppb.EngineProtection_ENGINE_PROTECTION_STANDARD) {
		t.Fatal("incorrect attestation")
	}
}

func TestStorageFallbackRefusesProtectedTurns(t *testing.T) {
	// Even an engine reporting the highest level is refused once its
	// storage fell back: only turns asking no protection run, told so.
	h := Server{Attest: func(_ bridge.Engine, a *apppb.ExitAttestation) {
		a.Level = apppb.EngineProtection_ENGINE_PROTECTION_AT_REST_SEALED
		a.PlaintextFallback = true
	}}
	for _, require := range []apppb.ProtectionRequirement{
		apppb.ProtectionRequirement_PROTECTION_REQUIREMENT_AT_REST_SEALED,
		apppb.ProtectionRequirement_PROTECTION_REQUIREMENT_EPHEMERAL_OK,
	} {
		ch := &attestChannel{}
		open := &apppb.EngineOpen{RequireProtection: require, AttestVersion: 1}
		if _, err := h.announce(t.Context(), ch, open, nil, nil); err != storageUnavailable {
			t.Fatalf("%s: expected refusal, got %v", require, err)
		}
		b, err := bridge.ReadChunked(t.Context(), ch, 4096)
		var a apppb.ExitAttestation
		if err != nil || proto.Unmarshal(b, &a) != nil || !a.PlaintextFallback {
			t.Fatal("fallback not attested")
		}
	}
	a, err := h.announce(t.Context(), &attestChannel{}, &apppb.EngineOpen{}, nil, nil)
	if err != nil || !a.PlaintextFallback {
		t.Fatal("unprotected turn refused or not told of the fallback", err)
	}
}

func TestResumeChecksOriginalProtection(t *testing.T) {
	const standard = apppb.EngineProtection_ENGINE_PROTECTION_STANDARD
	const sealed = apppb.EngineProtection_ENGINE_PROTECTION_AT_REST_SEALED
	const require = apppb.ProtectionRequirement_PROTECTION_REQUIREMENT_AT_REST_SEALED
	for _, level := range []apppb.EngineProtection{standard, sealed} {
		t.Run(level.String(), func(t *testing.T) {
			var answers Answers
			open := &apppb.EngineOpen{Agent: "claude", Session: "synthetic"}
			key := func(body string) [32]byte {
				t.Helper()
				k, err := AnswerKey([32]byte{1}, open, []byte(body))
				if err != nil {
					t.Fatal(err)
				}
				return k
			}
			if level == sealed {
				open.RequireProtection = require
				open.AttestVersion = 1
			}
			a, start, err := answers.join(key("turn"), 0, false, &apppb.ExitAttestation{Level: level}, open.RequireProtection)
			if err != nil || !start {
				t.Fatal("could not start original answer", err)
			}
			for _, event := range []string{"first", "second"} {
				if err := answers.add(a, []byte(event), event == "second"); err != nil {
					t.Fatal(err)
				}
			}
			answers.end(a, nil, true)
			open.ResumeFrom = 1
			open.RequireProtection = require
			open.AttestVersion = 1
			resume := func(body string) (*answer, bool, error) {
				return answers.join(key(body), int(open.ResumeFrom), true, &apppb.ExitAttestation{Level: sealed}, open.RequireProtection)
			}
			if _, _, err := resume("different"); err != errAnswerGone {
				t.Fatalf("missing answer: %v", err)
			}
			got, start, err := resume("turn")
			if level == standard {
				if err != protectionChanged || got != nil || start {
					t.Fatalf("expected refusal, got %v", err)
				}
			} else {
				if err != nil || start || got != a {
					t.Fatalf("did not reuse original answer: %v", err)
				}
				events, _, _, _, err := answers.next(got, 1)
				if err != nil || len(events) != 1 || string(events[0]) != "second" {
					t.Fatal("wrong resume offset")
				}
			}
			open.ResumeFrom = 0
			if _, start, err := resume("different"); err != nil || !start {
				t.Fatal("zero offset miss did not start a turn")
			}
		})
	}
}

func TestTurnWireBufferErased(t *testing.T) {
	for _, n := range []int{31, 32, 33} {
		b, err := proto.Marshal(&apppb.BridgeTurn{SealKey: bytes.Repeat([]byte{7}, n)})
		if err != nil {
			t.Fatal(err)
		}
		turn, err := decodeTurn(b, "codex")
		if err != nil || turn.SealKey != nil || !bytes.Equal(b, make([]byte, len(b))) {
			t.Fatal("retained key bytes")
		}
	}
	b := []byte{0x4a, 3, 1}
	if _, err := decodeTurn(b, "claude"); err == nil || !bytes.Equal(b, make([]byte, len(b))) {
		t.Fatal("malformed body retained")
	}
}

func TestProtectedRequestDoesNotJoinUnprotectedAnswer(t *testing.T) {
	var answers Answers
	sealed := &apppb.ExitAttestation{Level: apppb.EngineProtection_ENGINE_PROTECTION_AT_REST_SEALED}
	key := [32]byte{7}
	if _, start, err := answers.join(key, 0, false, sealed, apppb.ProtectionRequirement_PROTECTION_REQUIREMENT_UNSPECIFIED); err != nil || !start {
		t.Fatal("unprotected answer not started", err)
	}
	if _, _, err := answers.join(key, 0, false, sealed, apppb.ProtectionRequirement_PROTECTION_REQUIREMENT_AT_REST_SEALED); err != protectionChanged {
		t.Fatalf("protected request joined an unprotected answer: %v", err)
	}
}

// With the switch off, no engine's report reaches a borrower as more
// than STANDARD, in the attestation or the handshake.
func TestSwitchOffAttestsStandard(t *testing.T) {
	if exitProtectionEnabled {
		t.Skip("Exit protection is on")
	}
	h := Server{Attest: func(_ bridge.Engine, a *apppb.ExitAttestation) {
		a.Level = apppb.EngineProtection_ENGINE_PROTECTION_AT_REST_SEALED
	}}
	if a := h.attestation(nil, nil); a.Level != apppb.EngineProtection_ENGINE_PROTECTION_STANDARD {
		t.Fatalf("attestation: %v", a.Level)
	}
	ch := &attestChannel{}
	open := &apppb.EngineOpen{RequireProtection: apppb.ProtectionRequirement_PROTECTION_REQUIREMENT_AT_REST_SEALED, AttestVersion: 1}
	if _, err := h.announce(t.Context(), ch, open, nil, nil); err != protectionChanged {
		t.Fatalf("sealed turn taken with the switch off: %v", err)
	}
	b, err := bridge.ReadChunked(t.Context(), ch, 4096)
	var a apppb.ExitAttestation
	if err != nil || proto.Unmarshal(b, &a) != nil || a.Level != apppb.EngineProtection_ENGINE_PROTECTION_STANDARD {
		t.Fatal("handshake claimed protection")
	}
}
