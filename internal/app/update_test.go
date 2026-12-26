package app

import (
	"context"
	"errors"
	"strings"
	"testing"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

type fakeUpdates struct {
	installs int
	err      error
}

func (u *fakeUpdates) CheckUpdate() UpdateInfo { return UpdateInfo{State: UpdateChecking} }

func (u *fakeUpdates) InstallUpdate(context.Context, string) (UpdateInfo, error) {
	u.installs++
	return UpdateInfo{State: UpdateDownloading}, u.err
}

func (u *fakeUpdates) SetUpdateAutoCheck(on bool) (UpdateInfo, error) {
	return UpdateInfo{AutoCheck: on}, nil
}

func install(t *testing.T, f *fixture, force bool) ([]byte, error) {
	t.Helper()
	args, err := proto.Marshal(&apppb.InstallUpdate{Force: force})
	if err != nil {
		t.Fatal(err)
	}
	return updateInstaller{f.app}.Query(f.ctx, keywire.Peer{}, args)
}

func TestInstallUpdateRefusedWhileTurnsRunUnlessForced(t *testing.T) {
	updates := &fakeUpdates{}
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) { a.Updates = updates })
	create(f)
	f.must("session.send", send("hello"))
	f.started("hello")
	var r *state.Rejection
	if _, err := install(t, f, false); !errors.As(err, &r) || r.Code != "running" || updates.installs != 0 {
		t.Fatalf("install while a turn runs = %v after %d installs", err, updates.installs)
	}
	b, err := install(t, f, true)
	var row apppb.Update
	if err != nil || proto.Unmarshal(b, &row) != nil || row.GetState() != apppb.UpdateState_UPDATE_STATE_DOWNLOADING || updates.installs != 1 {
		t.Fatalf("forced install = %v, %v after %d installs", &row, err, updates.installs)
	}
	f.agent.release <- nil
	f.waitIdle(sid)
	updates.err = ErrNoUpdate
	if _, err := install(t, f, false); !errors.As(err, &r) || r.Code != "unavailable" {
		t.Fatalf("install of nothing = %v", err)
	}
}

func TestRequiredUpdateAuditNamesNodeAsInitiator(t *testing.T) {
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(*App) {})
	if err := f.app.AuditRequiredUpdate(f.ctx, "2.0.0"); err != nil {
		t.Fatal(err)
	}
	rows := f.rows(audit)
	if len(rows) != 1 {
		t.Fatalf("audit rows = %d", len(rows))
	}
	for _, b := range rows {
		event := &apppb.AuditEvent{}
		if err := proto.Unmarshal(b, event); err != nil {
			t.Fatal(err)
		}
		if event.GetKind() != apppb.AuditKind_AUDIT_KIND_REQUIRED_UPDATE || event.GetReason() != "2.0.0" || len(event.GetBy()) != 0 {
			t.Fatalf("required update audit: %v", event)
		}
	}
}

func TestUpdatePauseNeverCancelsAnActiveTurn(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.must("session.send", send("alive"))
	f.started("alive")
	if _, err := f.app.PauseTurns(false); err == nil {
		t.Fatal("paused with an active turn")
	}
	f.app.mu.Lock()
	active := f.app.active[sid]
	f.app.mu.Unlock()
	if active == nil || active.ctx.Err() != nil {
		t.Fatal("update interrupted the turn")
	}
	f.agent.release <- nil
	f.waitIdle(sid)
	var resume func()
	f.eventually("pause when idle", func() bool {
		var err error
		resume, err = f.app.PauseTurns(false)
		return err == nil
	})
	defer resume()
	f.reject("busy", "session.send", send("blocked"))
	resume()
	f.must("session.send", send("resumed"))
	f.started("resumed")
	f.agent.release <- nil
	f.waitIdle(sid)
}

func TestUpdateInternalMethodsDenyHTTPToken(t *testing.T) {
	a := &App{}
	token := &apppb.Token{Id: sid}
	ctx := withToken(t.Context(), token)
	peer := keywire.Peer{Key: tokenPeerKey(sid)}
	for name, kind := range map[string]state.Kind{inspectUpdateQuery: state.KindQuery, applyUpdateCommand: state.KindCommand, updateSetQuery: state.KindCommand} {
		if err := a.Authorize(ctx, state.AuthRequest{Peer: peer, Kind: kind, Name: name}); err == nil {
			t.Errorf("token allowed %s", name)
		}
	}
}

func (u *fakeUpdates) InspectUpdate(_ context.Context, check bool) (UpdateInfo, string, *apppb.PlannedUpdate, error) {
	var target *apppb.PlannedUpdate
	if check {
		target = &apppb.PlannedUpdate{Version: "2", Built: 2, Sha256: strings.Repeat("a", 64)}
	}
	return UpdateInfo{Version: "1", Built: 1}, "linux-amd64", target, nil
}

func (u *fakeUpdates) ApplyUpdate(ctx context.Context, plan *apppb.PlannedUpdate) (UpdateInfo, error) {
	if plan.Version != "2" {
		return UpdateInfo{}, errors.New("wrong release")
	}
	return u.InstallUpdate(ctx, plan.Sha256)
}

func TestUpdateOverOwnerConnection(t *testing.T) {
	one, _, nodes, _ := newNodeFixtures(t, func(a *App) { a.Updates = &fakeUpdates{} })
	target := nodes.other.ID
	status, err := one.app.OwnerUpdate(one.ctx, target, false, nil)
	if err != nil || status.Target != nil || status.Current.Version != "1" {
		t.Fatalf("status: %v %v", status, err)
	}
	plan, err := one.app.OwnerUpdate(one.ctx, target, true, nil)
	if err != nil || plan.GetTarget().GetVersion() != "2" {
		t.Fatalf("plan: %v %v", plan, err)
	}
	result, err := one.app.OwnerUpdate(one.ctx, target, false, plan.Target)
	if err != nil || result.GetCurrent().GetState() != apppb.UpdateState_UPDATE_STATE_DOWNLOADING {
		t.Fatalf("apply: %v %v", result, err)
	}
}

type refusingUpdates struct{ countedUpdates }

func (u *refusingUpdates) InspectUpdate(ctx context.Context, check bool) (UpdateInfo, string, *apppb.PlannedUpdate, error) {
	info, platform, target, err := u.countedUpdates.InspectUpdate(ctx, check)
	info.AvailableRefused = true
	info.AvailableSHA256 = strings.Repeat("a", 64)
	info.State, info.Error = UpdateError, "trial failed"
	return info, platform, target, err
}

// Updating every Node passes over one that refuses the release, and says
// so; only a retry asked of that Node installs it.
func TestUpdateAllLeavesARefusedRelease(t *testing.T) {
	u := &refusingUpdates{}
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) { a.Updates = u })
	args := mustMarshal(&apppb.UpdateAll{OperationId: "all", Force: true})
	b, err := f.app.updateBatch(f.ctx, keywire.Peer{}, args)
	var all apppb.UpdateAllResult
	if err != nil || proto.Unmarshal(b, &all) != nil || len(all.Results) != 1 || all.Results[0].Code != "refused" || u.applied.Load() != 0 {
		t.Fatalf("update all: %v, %v, %d installs", &all, err, u.applied.Load())
	}
	_, self := f.app.self()
	if _, err := f.app.inspectAndApply(f.ctx, self, true, updateConsent{retrySHA256: strings.Repeat("a", 64)}); err != nil || u.applied.Load() != 1 {
		t.Fatalf("retry: %v, %d installs", err, u.applied.Load())
	}
}
