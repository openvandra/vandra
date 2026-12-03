package app

import (
	"context"
	"testing"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"github.com/Bowl42/vandra/internal/router"
	"google.golang.org/protobuf/proto"
)

func TestExitParticipationSuspendsRetainedGrant(t *testing.T) {
	f := exitHost(t)
	kp, _, peer := f.redeem(t)
	ctx, finish, err := (exitAdapter{f.app}).Begin(f.ctx, peer, &apppb.EngineOpen{Agent: "gate"})
	if err != nil {
		t.Fatal(err)
	}
	defer finish(nil)
	if err := f.app.setExitParticipation(f.ctx, true); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ctx.Done():
	default:
		t.Fatal("hosted turn survived Exit off")
	}
	if _, err := f.app.createExitOffer(f.ctx, &apppb.CreateExitOffer{}); rejected(err) != "unavailable" {
		t.Fatalf("off offer: %v", err)
	}
	if err := f.app.checkExitPeer(f.ctx, peer, nil); rejected(err) != "forbidden" {
		t.Fatalf("off authorization: %v", err)
	}
	if _, _, ok := f.app.admitExit(peer.Guest.Share, keywire.Grantee{Anonymous: true, ID: [32]byte(kp.Public)}); ok {
		t.Fatal("off grant admitted")
	}
	if _, _, err := (exitAdapter{f.app}).Begin(f.ctx, peer, &apppb.EngineOpen{Agent: "gate"}); rejected(err) != "forbidden" {
		t.Fatalf("off turn: %v", err)
	}
	if err := f.app.setExitParticipation(f.ctx, false); err != nil {
		t.Fatal(err)
	}
	if err := f.app.checkExitPeer(f.ctx, peer, &apppb.EngineOpen{Agent: "gate"}); err != nil {
		t.Fatalf("retained grant did not resume: %v", err)
	}
}

func TestExitParticipationRefusesBorrowingAndCancelsCalls(t *testing.T) {
	host := exitHost(t)
	f, _, _, _ := newNodeFixtures(t, withBridges(t))
	p := addRouterExit(t, host, f)
	if err := host.app.setExitParticipation(host.ctx, true); err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.refreshExitEngines(f.ctx, p.ExitId); err == nil {
		t.Fatal("off host answered discovery")
	}
	if err := host.app.setExitParticipation(host.ctx, false); err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.refreshExitEngines(f.ctx, p.ExitId); err != nil {
		t.Fatalf("restored host discovery: %v", err)
	}
	b, err := f.app.exitStatuses(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	status := &apppb.ExitStatuses{}
	if err := proto.Unmarshal(b, status); err != nil {
		t.Fatal(err)
	}
	if len(status.Exits) != 1 || status.Exits[0].Reachability != "reachable" {
		t.Fatalf("restored caller status: %v", status)
	}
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
	if _, err := f.app.refreshExitEngines(f.ctx, p.ExitId); rejected(err) != "unavailable" {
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
