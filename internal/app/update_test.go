package app

import (
	"context"
	"errors"
	"testing"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

type fakeUpdates struct {
	installs int
	err      error
}

func (u *fakeUpdates) CheckUpdate() UpdateInfo { return UpdateInfo{State: UpdateChecking} }

func (u *fakeUpdates) InstallUpdate(context.Context) (UpdateInfo, error) {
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
