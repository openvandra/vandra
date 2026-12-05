package app

import (
	"testing"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// Only those who may change the Node's settings choose to hide its Exit's
// engine errors, and the choice outlives turning Exits off and a restart.
func TestExitEngineErrorsChoiceIsKept(t *testing.T) {
	f := newFixture(t)
	devices := newFakeDevices()
	f.app.Devices = devices
	permanent, temporary := peerOf(1, keywire.RoleMember), peerOf(2, keywire.RoleMember)
	devices.standings[permanent.Key.String()] = "member"
	devices.standings[temporary.Key.String()] = "temporary"
	b, _ := proto.Marshal(&apppb.SetExitEngineErrors{Hide: true})
	q := exitErrorsSetter{f.app}
	if _, err := q.Query(f.ctx, temporary, b); rejected(err) != "forbidden" {
		t.Fatalf("unauthorized setting: %v", err)
	}
	if f.app.ExitHidesEngineErrors() {
		t.Fatal("engine errors hidden by default")
	}
	if _, err := q.Query(f.ctx, permanent, b); err != nil {
		t.Fatal(err)
	}
	if err := f.app.setExitParticipation(f.ctx, true); err != nil {
		t.Fatal(err)
	}
	f.app.exitHideErrors.Store(false)
	if err := f.app.ConfigureExits(f.ctx, nil); err != nil {
		t.Fatal(err)
	}
	if !f.app.ExitHidesEngineErrors() || !f.app.exitOff.Load() {
		t.Fatal("choice lost")
	}
}
