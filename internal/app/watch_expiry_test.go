package app

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
)

func TestWatchExpiryReleasesSecretsWhileDeliveryWaits(t *testing.T) {
	f, _ := newMessagingFixture(t)
	// Only the simulated clock should sweep these files.
	sweeper := &App{Secrets: t.TempDir(), srv: f.app.srv}
	// A repeating poll matched half a second before expiry. Its wake
	// could not fit and is due to be retried a second later.
	expires := time.Now().Add(time.Hour)
	w := &sessionWatch{
		ID: uri.NewID().String(), Session: sidA, Mode: "poll", Name: "Build",
		Secrets: true, Fires: 1, MaxFires: 2, LastResult: "matched", Deliver: true, Every: time.Minute,
		Expires: expires, Next: expires.Add(500 * time.Millisecond),
	}
	if err := f.app.srv.Update(f.ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, sidA)
		if err != nil {
			return err
		}
		if err := putWatchRow(tx, watchIndex, []string{w.ID}); err != nil {
			return err
		}
		delivery := watchDelivery{Text: watchText(w, "done", expires.Add(-500*time.Millisecond), time.Time{}), Wake: &apppb.WatchWake{Id: w.ID, Name: w.Name, Reason: "matched"}}
		if err := putWatchRow(tx, "wake/"+w.ID, delivery); err != nil {
			return err
		}
		return saveWatch(tx, s, w)
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(sweeper.watchSecretDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(sweeper.watchSecretDir(), w.ID)
	if err := writeFile(sweeper.watchSecretDir(), path, []byte(`{"Values":{"BUILD":"synthetic"}}`)); err != nil {
		t.Fatal(err)
	}
	scan := func(at time.Time) time.Time {
		t.Helper()
		jobs, live, next, err := f.app.scanWatches(f.ctx, nil, at)
		if err != nil || len(jobs) != 0 {
			t.Fatalf("scan: %v jobs, %v", len(jobs), err)
		}
		sweeper.sweepWatchSecrets(f.ctx, live, at)
		return next
	}
	next := scan(expires.Add(-time.Millisecond))
	if _, err := os.Stat(path); err != nil {
		t.Fatal("credentials lost before expiry", err)
	}
	scan(expires)
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("pending wake kept expired credentials", err)
	}
	if !next.Equal(expires) {
		t.Fatalf("next scan at %v, want expiry %v", next, expires)
	}
	scan(w.Next)
	waitForWatch(t, f.ctx, func() bool { return findWatchWake(f, sidA, "done") })
}
