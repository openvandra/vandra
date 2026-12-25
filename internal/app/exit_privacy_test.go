package app

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"testing"
	"testing/synctest"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

type attestChannel struct {
	fail     error
	frame    []byte
	received int
	sent     [][]byte
}

func (c *attestChannel) Recv(ctx context.Context) ([]byte, error) {
	c.received++
	if c.fail != nil {
		return nil, c.fail
	}
	if c.frame == nil {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	b := c.frame
	c.frame = nil
	return b, nil
}
func (c *attestChannel) Send(_ context.Context, b []byte) error {
	c.sent = append(c.sent, bytes.Clone(b))
	return nil
}
func (c *attestChannel) Close() error { return nil }

func TestExitPrivateChannel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := &apppb.ExitAttestation{Version: 1, Agent: "claude", Provider: "endpoint", CliVerified: true, PluginGen: make([]byte, 16), RootId: make([]byte, 32), VaultId: make([]byte, 32)}
		open := &apppb.EngineOpen{Agent: a.Agent, Provider: a.Provider, AttestVersion: 1}
		check := func(attest *apppb.ExitAttestation, strict, allow bool) {
			t.Helper()
			c := new(attestChannel)
			if attest != nil {
				b, err := proto.Marshal(attest)
				if err != nil {
					t.Fatal(err)
				}
				c.frame = append(binary.AppendUvarint(nil, uint64(len(b))), b...)
			}
			warned := false
			ctx := context.WithValue(t.Context(), exitPolicyKey{}, exitPolicy{strict: strict, warn: func(v bool) error { warned = v; return nil }})
			err := writeBridgeTurn(ctx, c, open, []byte("synthetic body"))
			if allow {
				if err != nil || len(c.sent) != 1 || !bytes.HasSuffix(c.sent[0], []byte("synthetic body")) {
					t.Fatalf("valid channel refused %v", err)
				}
				if open.RequireProtection == 0 && c.received != 0 {
					t.Fatal("unexpected handshake")
				}
				if open.RequireProtection != 0 && attest.Swap == 0 && !warned {
					t.Fatal("unknown swap without warning")
				}
			} else if err != unprotectedExit || len(c.sent) != 0 {
				t.Fatal("invalid attestation allowed a write")
			}
		}
		for i, row := range [][]bool{{true, true, true}, {false, true, true}, {false, false, true}} {
			open.RequireProtection = apppb.ProtectionRequirement(i)
			for j, allow := range row {
				a.Level = []apppb.EngineProtection{apppb.EngineProtection_ENGINE_PROTECTION_STANDARD, apppb.EngineProtection_ENGINE_PROTECTION_PROTECTED_EPHEMERAL, apppb.EngineProtection_ENGINE_PROTECTION_AT_REST_SEALED}[j]
				check(a, false, allow)
			}
		}
		check(nil, false, false)
		check(a, true, false)
		for _, mutate := range []func(*apppb.ExitAttestation){
			func(v *apppb.ExitAttestation) { v.Version++ }, func(v *apppb.ExitAttestation) { v.Agent = "codex" }, func(v *apppb.ExitAttestation) { v.Provider = "" }, func(v *apppb.ExitAttestation) { v.Level = 99 }, func(v *apppb.ExitAttestation) { v.Swap = 99 }, func(v *apppb.ExitAttestation) { v.CliVerified = false }, func(v *apppb.ExitAttestation) { v.ProtoReflect().SetUnknown([]byte{0xf8, 0x01, 1}) },
		} {
			v := proto.CloneOf(a)
			mutate(v)
			check(v, false, false)
		}
		a.Swap = apppb.SwapStatus_SWAP_STATUS_ENCRYPTED
		check(a, true, true)
		open.ResumeFrom = 1
		check(nil, false, false)
	})
}

// A link lost or a grant refused while waiting for the attestation is told
// as itself, for the caller to retry or report, not as an unprotected Exit.
func TestAttestationWaitKeepsTransportFailures(t *testing.T) {
	forbidden := &state.Failure{Code: "forbidden", Message: "grant ended"}
	for _, fail := range []error{io.ErrUnexpectedEOF, forbidden} {
		c := &attestChannel{fail: fail}
		open := &apppb.EngineOpen{Agent: "claude", AttestVersion: 1, RequireProtection: apppb.ProtectionRequirement_PROTECTION_REQUIREMENT_AT_REST_SEALED}
		if err := writeBridgeTurn(t.Context(), c, open, []byte("synthetic body")); !errors.Is(err, fail) || len(c.sent) != 0 {
			t.Fatalf("got %v", err)
		}
	}
}
