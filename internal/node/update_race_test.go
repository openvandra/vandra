package node

import (
	"errors"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// Hold the first install just before replacement. A competing owner must
// be refused. A forced device request may join but cannot change the first
// install's admission policy or start an independent replacement.
func raceOwnerInstall(t *testing.T, m *updateManager, plan *apppb.PlannedUpdate, force bool) {
	t.Helper()
	var device *state.Client
	if force {
		device = updateDevice(t, m)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	var attempts atomic.Int32
	m.pauseTurns = func(bool) (func(), error) {
		if attempts.Add(1) == 1 {
			close(entered)
		}
		<-release
		return nil, errors.New("a new turn started during download")
	}
	if _, err := m.ApplyUpdate(t.Context(), plan); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-ctx(t).Done():
		t.Fatal("owner install never reached replacement")
	}
	if force {
		b, err := proto.Marshal(&apppb.InstallUpdate{Force: true})
		if err != nil {
			t.Fatal(err)
		}
		command(t, device, "node.installUpdate", b)
	} else if _, err := m.ApplyUpdate(t.Context(), plan); !errors.Is(err, app.ErrNoUpdate) {
		t.Errorf("second owner install: %v", err)
	}
	unblock()
	m.wg.Wait()
	if attempts.Load() != 1 {
		t.Errorf("reached replacement %d times", attempts.Load())
	}
}

// Force is handled by the application, so go through its device command.
func updateDevice(t *testing.T, m *updateManager) *state.Client {
	t.Helper()
	dir := shortDir(t)
	kp, records := memberOf(t, dir)
	id, err := loadIdentity(dir)
	if err != nil {
		t.Fatal(err)
	}
	a := app.New()
	a.Updates = m
	srv := registerTestApp(t, a)
	n, err := keywire.New(keywire.Config{
		Domain: app.Domain, App: appName, Network: id.Network, Keypair: id.Keypair, Signer: id.Signer, Roster: id.Roster,
		Limits: keywire.DefaultLimits(), Extensions: []keywire.Extension{srv.Extension()},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.Close() })
	hs := httptest.NewServer(n)
	t.Cleanup(hs.Close)
	dev := memberClient(t, id.Network, kp, records)
	if err := dev.Connect(ctx(t), "ws"+strings.TrimPrefix(hs.URL, "http"), id.Keypair.Public); err != nil {
		t.Fatal(err)
	}
	cl, err := state.NewClient(connOf(t, dev), state.ClientOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return cl
}
