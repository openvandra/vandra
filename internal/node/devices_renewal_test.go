package node

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/openvandra/keywire/go"
)

func TestConnectedRenewalPublishesDeviceState(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d, key, now := temporaryDevice(t)
		offline := keywire.Key{10}
		if err := d.roster.Grant(d.signer, keywire.Grant{Kind: keywire.GrantMember, Noise: offline, Name: "Offline", Expires: now.Add(keywire.TemporaryMember), Temporary: true}); err != nil {
			t.Fatal(err)
		}
		original := deviceByKey(d, key).ExpiresMs
		var clock atomic.Int64
		clock.Store(now.UnixMilli())
		d.now = func() time.Time { return time.UnixMilli(clock.Load()) }
		d.live[key] = map[*keywire.Conn]struct{}{nil: {}}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var publications atomic.Int64
		d.onChange = func() { _ = d.info(); publications.Add(1) }
		stopped := make(chan struct{})
		go func() { d.watchRoster(ctx, func() {}, nil); close(stopped) }()
		renewed := make(chan struct{})
		go func() { d.renewal.Run(ctx, d.memberConnected, func(err error) { t.Error(err) }); close(renewed) }()
		synctest.Wait()
		before := publications.Load()
		clock.Add((2 * time.Hour).Milliseconds())
		time.Sleep(time.Hour)
		synctest.Wait()
		if deviceByKey(d, key).ExpiresMs != d.now().Add(keywire.TemporaryMember).UnixMilli() || publications.Load() <= before {
			t.Fatal("connected renewal did not publish device state")
		}
		if deviceByKey(d, offline).ExpiresMs != original {
			t.Fatal("renewed offline device")
		}
		cancel()
		<-stopped
		<-renewed
	})
}
