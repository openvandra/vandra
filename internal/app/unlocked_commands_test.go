package app

import (
	"context"
	"errors"
	"os"
	"sync/atomic"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

type blockingDiscoverAgent struct {
	Agent
	entered chan struct{}
	release chan struct{}
	calls   atomic.Int32
}

func (a *blockingDiscoverAgent) DiscoverModels(ctx context.Context) error {
	if a.calls.Add(1) == 1 {
		close(a.entered)
	}
	select {
	case <-a.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// A slow HandleUnlocked command (agent.discoverModels) must not hold State's
// write tx: a concurrent session.create proceeds while it runs, and a resend
// under the same command key waits for the single in-flight execution.
func TestUnlockedCommandDoesNotBlockConcurrentStateWrites(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var discover *blockingDiscoverAgent
	f := newFixtureWith(t, func(g *gate) Agent {
		discover = &blockingDiscoverAgent{Agent: g, entered: entered, release: release}
		return discover
	})
	cl := connectMemberClient(t, f)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	discoverArgs, _ := proto.Marshal(&apppb.DiscoverAgentModels{Agent: "gate"})
	cmdID := [16]byte{7, 7, 7}
	firstDone := make(chan error, 1)
	go func() {
		_, err := cl.CommandResult(ctx, cmdID, "agent.discoverModels", discoverArgs)
		firstDone <- err
	}()

	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("agent.discoverModels did not enter DiscoverModels")
	}

	// Resend with the same command key while in flight must join, not re-run.
	resendDone := make(chan error, 1)
	go func() {
		_, err := cl.CommandResult(ctx, cmdID, "agent.discoverModels", discoverArgs)
		resendDone <- err
	}()

	// A write command requiring State's write tx must finish while discoverModels is blocked.
	createArgs, _ := proto.Marshal(&apppb.CreateSession{
		Id:    sidA,
		Agent: "gate",
		Cwd:   t.TempDir(),
	})
	if _, err := cl.CommandResult(ctx, [16]byte{8, 8, 8}, "session.create", createArgs); err != nil {
		t.Fatalf("session.create while unlocked command running: %v", err)
	}

	close(release)
	for name, ch := range map[string]chan error{"first": firstDone, "resend": resendDone} {
		select {
		case err := <-ch:
			if err != nil {
				t.Fatalf("%s discoverModels: %v", name, err)
			}
		case <-ctx.Done():
			t.Fatalf("%s discoverModels did not complete", name)
		}
	}
	if got := discover.calls.Load(); got != 1 {
		t.Fatalf("DiscoverModels ran %d times for one command key, want 1", got)
	}
}

type failingAdmission struct {
	calls atomic.Int32
	err   error
}

func (a *failingAdmission) ConfigureAdmission(_ context.Context, id string, enabled bool, _ []byte, _ map[string]string) (AdmissionInfo, error) {
	a.calls.Add(1)
	if a.err != nil {
		return AdmissionInfo{ID: id, Name: "Synthetic", Enabled: enabled, Active: false}, a.err
	}
	return AdmissionInfo{ID: id, Name: "Synthetic", Enabled: enabled, Active: true}, nil
}

func (a *failingAdmission) AdmissionInfos() []AdmissionInfo { return nil }

// When admission.configure hits a plugin internal error or busy lock, it must
// return a plain error (not a recorded *state.Rejection) so a resend reruns,
// while any updated AdmissionInfo still persists.
func TestAdmissionConfigureTransientFailurePreservesStateAndReruns(t *testing.T) {
	adm := &failingAdmission{err: errors.New("plugin failed to start")}
	devs := newFakeDevices()
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) {
		a.Admission = adm
		a.Devices = permanentDevices{devs}
	})
	cl := connectMemberClient(t, f)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	args, _ := proto.Marshal(&apppb.ConfigureAdmission{Id: "tailscale", Enabled: true})
	cmdID := [16]byte{9, 1}
	_, err := cl.CommandResult(ctx, cmdID, "admission.configure", args)
	if err == nil {
		t.Fatal("expected admission.configure error")
	}
	var rej *state.Rejection
	if errors.As(err, &rej) {
		t.Fatalf("plugin internal error recorded rejection %v; must stay transient", rej)
	}
	raw, ok := f.rows(admissionName)["tailscale"]
	if !ok {
		t.Fatal("admission row was discarded on failure")
	}
	var saved apppb.AdmissionSettings
	if err := proto.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	if !saved.GetEnabled() || saved.GetActive() || saved.GetName() != "Synthetic" {
		t.Fatalf("saved admission = %+v", &saved)
	}

	// Concurrent TryLock contention must also return a plain error.
	f.app.admissionMu.Lock()
	_, busyErr := cl.CommandResult(ctx, [16]byte{9, 2}, "admission.configure", args)
	f.app.admissionMu.Unlock()
	if busyErr == nil || errors.As(busyErr, &rej) {
		t.Fatalf("admission busy err = %v, want non-rejection error", busyErr)
	}

	// Once the plugin recovers, resending under the SAME command key reruns and succeeds.
	adm.err = nil
	if _, err := cl.CommandResult(ctx, cmdID, "admission.configure", args); err != nil {
		t.Fatalf("admission.configure resend: %v", err)
	}
	if got := adm.calls.Load(); got != 2 {
		t.Fatalf("ConfigureAdmission calls = %d, want 2", got)
	}
}

// A transient Cloudflare network failure on disconnect must return a plain
// error so a resend under the same command key retries and succeeds.
func TestCloudflareDisconnectNetworkFailureRerunsOnResend(t *testing.T) {
	fake := &fakeDeployer{fail: errors.New("network timeout")}
	r := &testRelays{}
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) {
		a.Relays = r
		a.Nodes = &testNodes{network: keywire.NetworkID{0xab, 0xcd}, self: keywire.NodeID{1}, down: true}
		a.Cloudflare = fake
		a.CloudflareFile = t.TempDir() + "/cf.json"
		a.cf.jobs = make(chan cloudflareJob, 1)
		a.cf.poke = make(chan struct{}, 1)
	})
	keepToken(t, f.app)
	cl := connectMemberClient(t, f)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	args, _ := proto.Marshal(&apppb.DisconnectCloudflare{DeleteWorker: true})
	cmdID := [16]byte{9, 3}
	_, err := cl.CommandResult(ctx, cmdID, disconnectCloudflareQuery, args)
	if err == nil {
		t.Fatal("expected disconnect error on network failure")
	}
	var rej *state.Rejection
	if errors.As(err, &rej) {
		t.Fatalf("network disconnect failure recorded rejection %v; must stay transient", rej)
	}

	fake.mu.Lock()
	fake.fail = nil
	fake.mu.Unlock()

	if _, err := cl.CommandResult(ctx, cmdID, disconnectCloudflareQuery, args); err != nil {
		t.Fatalf("disconnect resend after network recovery: %v", err)
	}
	if f.app.heldCloudflare().live() {
		t.Fatal("Cloudflare token was not forgotten after disconnect resend")
	}
}

// If exit.add fails transiently after consuming the one-time invite on the
// Exit host, resending under the same command key must reuse the persisted
// redeemed grant instead of failing on the spent invite.
func TestExitAddResendReusesConsumedInvite(t *testing.T) {
	host := exitHost(t)
	var failOnce atomic.Bool
	failOnce.Store(true)
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) {
		a.Secrets = t.TempDir()
		a.afterExitRedeem = func() error {
			if failOnce.Swap(false) {
				return errors.New("simulated transient error after invite redemption")
			}
			return nil
		}
	})
	cl := connectMemberClient(t, f)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	args, _ := proto.Marshal(&apppb.RedeemExit{
		Invitation:    &apppb.AddExit{Offer: host.offer, InvitePrivate: host.private},
		DialAddresses: host.dialAddresses(t),
	})
	cmdID := [16]byte{5, 4, 3, 2}

	// First attempt redeems the one-time invite on the Exit host, persists the
	// redeemed grant under the command key, then hits the simulated transient error.
	if _, err := cl.CommandResult(ctx, cmdID, "exit.add", args); err == nil {
		t.Fatal("first exit.add unexpectedly succeeded")
	}
	if failOnce.Load() {
		t.Fatal("first exit.add failed before invite redemption completed")
	}

	// Resend with a DIFFERENT command key must fail (proving the one-time
	// invite was already consumed on the Exit host).
	if _, err := cl.CommandResult(ctx, [16]byte{9, 9, 9, 9}, "exit.add", args); err == nil {
		t.Fatal("spent invite was accepted under a fresh command key")
	}

	// Resend under the ORIGINAL command key reuses the saved redeemed grant
	// and succeeds without touching the spent invite again.
	firstRes, err := cl.CommandResult(ctx, cmdID, "exit.add", args)
	if err != nil {
		t.Fatalf("exit.add resend under same command key failed: %v", err)
	}
	// Another resend replays the recorded outcome with identical result bytes.
	secondRes, err := cl.CommandResult(ctx, cmdID, "exit.add", args)
	if err != nil {
		t.Fatalf("exit.add outcome replay failed: %v", err)
	}
	if len(firstRes) != len(secondRes) {
		t.Fatalf("replay mismatch: %x vs %x", firstRes, secondRes)
	}
	if got := len(f.rows(exits)); got != 1 {
		t.Fatalf("saved exits = %d, want 1", got)
	}
}

// Transient remote refusals or unusable engine listings after invite redemption
// must return a plain error so the redeemed grant survives and a resend retries.
func TestExitAddPreservesRedeemedGrantOnPostRedemptionListingFailure(t *testing.T) {
	host := exitHost(t)
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) {
		a.Secrets = t.TempDir()
	})
	cl := connectMemberClient(t, f)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	// Temporarily turn off gate's own engine on the lender so bridge.engines
	// returns no usable entries after the one-time invite has been redeemed.
	host.must("agent.setOwn", &apppb.SetAgentOwn{Agent: "gate", Off: proto.Bool(true)})

	args, _ := proto.Marshal(&apppb.RedeemExit{
		Invitation:    &apppb.AddExit{Offer: host.offer, InvitePrivate: host.private},
		DialAddresses: host.dialAddresses(t),
	})
	cmdID := [16]byte{6, 5, 4, 3}
	_, err := cl.CommandResult(ctx, cmdID, "exit.add", args)
	if err == nil {
		t.Fatal("expected exit.add failure with no usable engines")
	}
	var rej *state.Rejection
	if errors.As(err, &rej) {
		t.Fatalf("post-redemption listing failure recorded rejection %v; must stay transient", rej)
	}

	// Re-enable gate's own engine on the lender; resending under the same
	// command key must reuse the preserved grant and succeed without
	// re-redeeming the spent invite.
	host.must("agent.setOwn", &apppb.SetAgentOwn{Agent: "gate", Off: proto.Bool(false)})

	if _, err := cl.CommandResult(ctx, cmdID, "exit.add", args); err != nil {
		t.Fatalf("exit.add resend after transient listing failure: %v", err)
	}
	if got := len(f.rows(exits)); got != 1 {
		t.Fatalf("saved exits = %d, want 1", got)
	}
}

// If the redemption record exists in sharePrivate but the saved Exit key file
// cannot be read, exit.add must reject clearly instead of falling through to
// re-redeem the spent one-time invite.
func TestExitAddRejectsUnreadableRedeemedKeyWithoutReRedeeming(t *testing.T) {
	host := exitHost(t)
	var failOnce atomic.Bool
	failOnce.Store(true)
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) {
		a.Secrets = t.TempDir()
		a.afterExitRedeem = func() error {
			if failOnce.Swap(false) {
				return errors.New("stop after persisting redemption")
			}
			return nil
		}
	})
	cl := connectMemberClient(t, f)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	args, _ := proto.Marshal(&apppb.RedeemExit{
		Invitation:    &apppb.AddExit{Offer: host.offer, InvitePrivate: host.private},
		DialAddresses: host.dialAddresses(t),
	})
	cmdID := [16]byte{7, 6, 5, 4}
	if _, err := cl.CommandResult(ctx, cmdID, "exit.add", args); err == nil {
		t.Fatal("first exit.add unexpectedly succeeded")
	}

	// Delete the saved Exit key file while leaving the sharePrivate redemption record.
	var redeemedID string
	for k, raw := range f.rows(sharePrivate) {
		if len(k) > len("exit-redeem/") && k[:len("exit-redeem/")] == "exit-redeem/" {
			var r apppb.Exit
			if proto.Unmarshal(raw, &r) == nil {
				redeemedID = r.GetId()
			}
		}
	}
	if redeemedID == "" {
		t.Fatal("expected persisted redemption record in sharePrivate")
	}
	if err := os.Remove(f.app.exitKeyPath(redeemedID)); err != nil {
		t.Fatal(err)
	}

	_, err := cl.CommandResult(ctx, cmdID, "exit.add", args)
	var rej *state.Rejection
	if !errors.As(err, &rej) || rej.Code != "unavailable" || rej.Message != "redeemed Exit key could not be read" {
		t.Fatalf("unreadable redeemed key err = %v, want unavailable rejection", err)
	}
}
