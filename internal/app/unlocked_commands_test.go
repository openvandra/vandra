package app

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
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
}

func (a *failingAdmission) ConfigureAdmission(_ context.Context, id string, enabled bool, _ []byte, _ map[string]string) (AdmissionInfo, error) {
	a.calls.Add(1)
	return AdmissionInfo{ID: id, Name: "Synthetic", Enabled: enabled, Active: false}, errors.New("plugin failed to start")
}

func (a *failingAdmission) AdmissionInfos() []AdmissionInfo { return nil }

// When admission.configure runs unlocked and rejects after updating plugin
// health, the published AdmissionInfo must survive the rejection, while an
// unauthorized caller must trigger no ConfigureAdmission call or write.
func TestAdmissionConfigureRefusalPreservesPublishedState(t *testing.T) {
	adm := &failingAdmission{}
	devs := newFakeDevices()
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) {
		a.Admission = adm
		a.Devices = permanentDevices{devs}
	})
	cl := connectMemberClient(t, f)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	args, _ := proto.Marshal(&apppb.ConfigureAdmission{Id: "tailscale", Enabled: true})
	_, err := cl.CommandResult(ctx, [16]byte{9, 1}, "admission.configure", args)
	var rej *state.Rejection
	if !errors.As(err, &rej) || rej.Code != "invalid" {
		t.Fatalf("admission.configure err = %v, want invalid rejection", err)
	}
	raw, ok := f.rows(admissionName)["tailscale"]
	if !ok {
		t.Fatal("admission row was discarded on refusal")
	}
	var saved apppb.AdmissionSettings
	if err := proto.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	if !saved.GetEnabled() || saved.GetActive() || saved.GetName() != "Synthetic" {
		t.Fatalf("saved admission = %+v", &saved)
	}
}
