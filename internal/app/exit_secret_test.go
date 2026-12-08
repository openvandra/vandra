package app

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

type exitLogCapture struct {
	sync.Mutex
	bytes.Buffer
	overflow bool
}

func (b *exitLogCapture) Write(p []byte) (int, error) {
	b.Lock()
	defer b.Unlock()
	if b.Len()+len(p) > 1<<20 {
		b.overflow = true
		return len(p), nil
	}
	return b.Buffer.Write(p)
}
func (b *exitLogCapture) leaked(secret string) bool {
	b.Lock()
	defer b.Unlock()
	return b.overflow || strings.Contains(b.String(), secret)
}

type secretExitEngine struct {
	*caller
	secret string
}

func (e *secretExitEngine) Serve(_ context.Context, _ BridgeCaller, p *Provider, _ *apppb.BridgeTurn, send func(*apppb.BridgeEvent) error) error {
	// Verify that the engine, rather than the grantee, holds the credential.
	if p == nil || !strings.Contains(seenProvider(p), e.secret) {
		return invalid("engine did not receive provider credential")
	}
	return send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Stop{Stop: &apppb.BridgeStop{Reason: apppb.BridgeStopReason_BRIDGE_STOP_REASON_END}}})
}

func TestExitProviderSecretNeverLeavesHost(t *testing.T) {
	var logs exitLogCapture
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(previous)
	f := exitHost(t)
	const secret = "synthetic-exit-provider-secret-sentinel"
	agent := f.app.agent("gate").(*caller)
	f.app.gens.register(Offered{ID: "gate", Name: "Synthetic engine", Agent: &secretExitEngine{agent, secret}}, "")
	f.must("provider.save", &apppb.SaveProvider{Id: relay, Name: "Synthetic Provider", Kind: apppb.ProviderKind_PROVIDER_KIND_ENDPOINT, Target: manualTarget("https://model.example.test", apppb.BaseMode_BASE_MODE_CHECKED), Dialects: []string{"anthropic.messages"}, Secret: secret})
	f.offer = f.offerFor(t, &apppb.ExitEntry{Agent: "gate", Provider: relay})
	kp, share, _ := f.redeem(t)
	cl := f.client(t, kp, share)
	check := func(b []byte, err error) {
		t.Helper()
		if bytes.Contains(b, []byte(secret)) || err != nil && strings.Contains(err.Error(), secret) {
			t.Fatal("provider secret escaped host")
		}
	}
	for _, query := range []string{enginesQuery, "providers.pull", "exits.shared", "unknown"} {
		b, err := cl.Query(f.ctx, query, nil)
		check(b, err)
	}
	for _, provider := range []string{relay, onward, ""} {
		err := exchangeBridge(f.ctx, cl, nil, &apppb.EngineOpen{Agent: "gate", Provider: provider}, callerAnswers{}, &apppb.BridgeTurn{Items: []*apppb.BridgeItem{{Kind: &apppb.BridgeItem_User{User: "hello"}}}}, func(e *apppb.BridgeEvent) error { b, err := proto.Marshal(e); check(b, err); return nil }, func(err error) error { check(nil, err); return err })
		check(nil, err)
		if provider == relay && err != nil {
			t.Fatal(err)
		}
		if provider != relay {
			mustRefuseExit(t, err)
		}
	}
	if logs.leaked(secret) {
		t.Fatal("provider secret logged")
	}
}
