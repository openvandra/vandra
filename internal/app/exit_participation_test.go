package app

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"github.com/Bowl42/vandra/internal/router"
	"google.golang.org/protobuf/proto"
)

func TestExitParticipationRefusesBorrowingAndCancelsCalls(t *testing.T) {
	host := exitHost(t)
	f, _, _, _ := newNodeFixtures(t, withBridges(t))
	p := addRouterExit(t, host, f)
	ctx, finish, err := f.app.beginExitCall(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer finish()
	before := f.rows(exits)
	if err := f.app.setExitParticipation(f.ctx, true); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ctx.Done():
	default:
		t.Fatal("borrowed call survived Exit off")
	}
	if _, _, err := f.app.exitClient(f.ctx, p.ExitId); rejected(err) != "unavailable" {
		t.Fatalf("off dial: %v", err)
	}
	if err := f.app.refreshExitEngines(f.ctx, p.ExitId); rejected(err) != "unavailable" {
		t.Fatalf("off discovery: %v", err)
	}
	if _, err := f.app.openBridge(f.ctx, &apppb.OpenBridge{Node: "exit:" + p.ExitId, Engine: p.Engine}); rejected(err) != "unavailable" {
		t.Fatalf("off bridge: %v", err)
	}
	if _, err := f.app.bridgeProvider(f.ctx, p.Id); rejected(err) != "unavailable" {
		t.Fatalf("off bridge preflight: %v", err)
	}
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		_, _, err := f.app.provider(tx, &apppb.Session{Provider: p.Id, Agent: "gate"})
		if rejected(err) != "unavailable" {
			t.Fatalf("off provider resolve: %v", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	count := 0
	f.app.exitRouterCandidates(f.ctx, p, "synthetic-model", nil, func(_ router.Candidate, _ *apppb.Provider) { count++ })
	if count != 0 {
		t.Fatal("off Node offered router candidates")
	}
	if len(f.rows(exits)) != len(before) {
		t.Fatal("Exit configuration removed")
	}
	if err := f.app.setExitParticipation(f.ctx, false); err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.openBridge(f.ctx, &apppb.OpenBridge{Node: "exit:" + p.ExitId, Engine: p.Engine}); err != nil {
		t.Fatalf("retained Exit did not resume: %v", err)
	}
}

func TestExitParticipationStandingPersistenceAndStartFlag(t *testing.T) {
	f := newFixture(t)
	devices := newFakeDevices()
	f.app.Devices = devices
	permanent, temporary := peerOf(1, keywire.RoleMember), peerOf(2, keywire.RoleMember)
	devices.standings[permanent.Key.String()] = "member"
	devices.standings[temporary.Key.String()] = "temporary"
	b, _ := proto.Marshal(&apppb.SetExitParticipation{Off: true})
	q := exitParticipationSetter{f.app}
	for _, peer := range []keywire.Peer{temporary, peerOf(3, keywire.RoleGuest), peerOf(4, keywire.RoleOwner)} {
		if _, err := q.Query(f.ctx, peer, b); rejected(err) != "forbidden" {
			t.Fatalf("unauthorized setting: %v", err)
		}
	}
	if _, err := q.Query(f.ctx, permanent, b); err != nil {
		t.Fatal(err)
	}
	if err := f.app.ConfigureExits(f.ctx, nil); err != nil {
		t.Fatal(err)
	}
	if !f.app.exitOff.Load() {
		t.Fatal("preference lost")
	}
	enabled := true
	if err := f.app.ConfigureExits(f.ctx, &enabled); err != nil {
		t.Fatal(err)
	}
	if f.app.exitOff.Load() {
		t.Fatal("start flag ignored")
	}
	if _, err := q.Query(f.ctx, permanent, b); rejected(err) != "unavailable" {
		t.Fatalf("fixed setting changed: %v", err)
	}
	if err := f.app.ConfigureExits(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if !f.app.exitOff.Load() {
		t.Fatal("start flag replaced preference")
	}
}

type deadlockTestExitHost struct {
	ExitHost
}

func (deadlockTestExitHost) SetEnabled(context.Context, bool) error              { return nil }
func (deadlockTestExitHost) SyncProviders(context.Context, []ExitProvider) error { return nil }
func (deadlockTestExitHost) Offer(context.Context, *apppb.CreateExitOffer, []ExitProvider) ([]byte, error) {
	return []byte("vandra-exit:synthetic"), nil
}
func (deadlockTestExitHost) Grants(context.Context) ([]*apppb.ExitGrant, error) { return nil, nil }
func (deadlockTestExitHost) SetExpiry(context.Context, *apppb.SetExitGrantExpiry) error {
	return nil
}

// Running exit commands (which hold keywire's command write tx) concurrently
// with background syncExitProviders (which reads state via srv.Update) must
// never deadlock on exitMu vs State's update mutex.
func TestExitCommandsAndSyncProvidersDoNotDeadlock(t *testing.T) {
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) {
		a.ExitHost = deadlockTestExitHost{}
		a.Devices = permanentDevices{newFakeDevices()}
	})
	cl := connectMemberClient(t, f)

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Add(2)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				_ = f.app.syncExitProviders(ctx)
			}
		}
	}()
	go func() {
		defer wg.Done()
		defer close(stop)
		for i := range 30 {
			setPart, _ := proto.Marshal(&apppb.SetExitParticipation{Off: i%2 == 1})
			if _, err := cl.CommandResult(ctx, [16]byte{1, byte(i)}, "exit.setParticipation", setPart); err != nil {
				t.Errorf("exit.setParticipation %d: %v", i, err)
				return
			}
			setErr, _ := proto.Marshal(&apppb.SetExitEngineErrors{Hide: i%2 == 0})
			if _, err := cl.CommandResult(ctx, [16]byte{2, byte(i)}, "exit.setErrors", setErr); err != nil {
				t.Errorf("exit.setErrors %d: %v", i, err)
				return
			}
			// Keep Exits enabled for offer and setExpiry.
			enablePart, _ := proto.Marshal(&apppb.SetExitParticipation{Off: false})
			if _, err := cl.CommandResult(ctx, [16]byte{3, byte(i)}, "exit.setParticipation", enablePart); err != nil {
				t.Errorf("exit.setParticipation enable %d: %v", i, err)
				return
			}
			offerReq, _ := proto.Marshal(&apppb.CreateExitOffer{Label: "peer", NoExpiry: true})
			if _, err := cl.CommandResult(ctx, [16]byte{4, byte(i)}, "exit.offer", offerReq); err != nil {
				t.Errorf("exit.offer %d: %v", i, err)
				return
			}
			expReq, _ := proto.Marshal(&apppb.SetExitGrantExpiry{Id: make([]byte, 16), NoExpiry: true})
			if _, err := cl.CommandResult(ctx, [16]byte{5, byte(i)}, "exit.setExpiry", expReq); err != nil {
				t.Errorf("exit.setExpiry %d: %v", i, err)
				return
			}
		}
	}()

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("deadlock between exit commands and syncExitProviders")
	}
}

type permanentDevices struct{ *fakeDevices }

func (d permanentDevices) Standing(string) (bool, bool) { return true, false }
