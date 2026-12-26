package node

import (
	"context"
	"io"
	"log/slog"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app"
)

func TestDeviceChangesPublishAfterUnlocking(t *testing.T) {
	d, err := loadTestDevices(t, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var lists [][]app.DeviceInfo
	d.onChange = func() {
		if !d.mu.TryLock() {
			t.Error("device lock held while publishing")
			return
		}
		d.mu.Unlock()
		if !d.appMu.TryLock() {
			t.Error("app key lock held while publishing")
			return
		}
		d.appMu.Unlock()
		lists = append(lists, d.info())
	}
	key := keywire.Key{1}
	if err := grantDevice(d, key); err != nil {
		t.Fatal(err)
	}
	if len(lists) != 1 || len(lists[0]) != 1 || lists[0][0].Key != key.String() || lists[0][0].Online {
		t.Fatalf("paired device: %+v", lists)
	}
	now := time.Now().Truncate(time.Millisecond)
	d.now = func() time.Time { return now }
	if err := d.seen(key); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Second)
	if err := d.seen(key); err != nil {
		t.Fatal(err)
	}
	if len(lists) != 3 || lists[2][0].LastSeenMs != now.UnixMilli() {
		t.Fatalf("last seen not published: %+v", lists)
	}
	oldApp := appKeyForTest(t, d)
	if len(lists) != 4 || len(lists[3]) != 2 {
		t.Fatalf("app key not published: %+v", lists)
	}
	if _, err := d.revoke(oldApp.Public.String()); err != nil {
		t.Fatal(err)
	}
	newApp := appKeyForTest(t, d).Public
	if len(lists) != 6 || len(lists[5]) != 2 || isAdmitted(d, oldApp.Public) {
		t.Fatal("app replacement not published")
	}
	if _, err := d.revoke(newApp.String()); err != nil {
		t.Fatal(err)
	}
	if len(lists) != 7 || len(lists[6]) != 1 {
		t.Fatal("app revoke not published")
	}
	if _, err := d.revoke(key.String()); err != nil {
		t.Fatal(err)
	}
	if len(lists) != 8 || len(lists[7]) != 0 {
		t.Fatal("revoke not published")
	}
}

// testApp builds an App with an empty in-memory state registered, as a
// Node does, for tests that publish into it.
func testApp(t *testing.T) *app.App {
	t.Helper()
	application := app.New()
	registerTestApp(t, application)
	return application
}

func registerTestApp(t *testing.T, application *app.App) *state.State {
	t.Helper()
	store, err := state.NewMemStore(state.DefaultMemLimits())
	if err != nil {
		t.Fatal(err)
	}
	srv, err := state.Open(context.Background(), state.Options{Store: store, Limits: app.Limits(), Collections: application.Collections(), Feeds: application.Feeds()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	if err := application.Register(srv); err != nil {
		t.Fatal(err)
	}
	return srv
}

func TestPublishingKeepsLatestDeviceState(t *testing.T) {
	d, err := loadTestDevices(t, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	application := testApp(t)
	published := &publications{}
	publishState(ctx(t), application, d, &pairings{}, Config{Log: slog.New(slog.NewTextHandler(io.Discard, nil)), hooks: published.hooks()})
	if len(published.paired()) != 0 || len(published.pending()) != 0 {
		t.Fatal("initial state not published")
	}
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Go(func() {
			if err := grantDevice(d, keywire.Key{byte(i), 1}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if got := published.paired(); len(got) != 16 || !reflect.DeepEqual(got, d.info()) {
		t.Fatalf("latest state lost: %+v", got)
	}
}

func TestPairingChangesPublish(t *testing.T) {
	d, err := loadTestDevices(t, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	application := testApp(t)
	published := &publications{}
	p := &pairings{}
	publishState(ctx(t), application, d, p, Config{Log: slog.New(slog.NewTextHandler(io.Discard, nil)), hooks: published.hooks()})
	wait, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	result := waitForAnswer(t, p, "123456", wait)
	eventually(t, func() bool { return len(published.pending()) > 0 })
	// The asking device's system comes with it, to draw it as what it is.
	if got := published.pending(); len(got) != 1 || got[0].Code != "123456" || got[0].OS != "macos" {
		t.Fatalf("pending pairing: %+v", got)
	}
	if !p.answer(p.list()[0].ID, true) || !pairingAnswer(t, result) {
		t.Fatal("pairing not allowed")
	}
	if len(published.pending()) != 0 {
		t.Fatal("answered pairing not removed")
	}
}
