package node

import (
	"context"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/openvandra/vandra/internal/app"
)

func TestEndpointSourcesReachPublishedRecord(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := testEndpointPublisher(t)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		stopped := make(chan struct{})
		go func() { p.run(ctx); close(stopped) }()
		synctest.Wait()
		p.setHTTPS(app.HTTPSInfo{URL: "https://secure.test/"})
		p.setLAN(app.LANInfo{URLs: []string{"http://node.local:7878/"}})
		p.setRelays([]string{"wss://relay.test/"})
		if err := AddEndpoint(p.dir, "https://user.test/"); err != nil {
			t.Fatal(err)
		}
		p.notify()
		synctest.Wait()
		time.Sleep(5 * time.Second)
		synctest.Wait()
		owner := p.id.Roster.Owners()[0]
		want := []string{"wss://user.test/ws", "wss://secure.test/ws", "ws://node.local:7878/ws"}
		if owner.Name != "Test node" || metaOS(owner.Meta) != nodeOS() || !slices.Equal(owner.Endpoints, want) || !slices.Equal(owner.Relays, []string{"wss://relay.test/"}) {
			t.Fatalf("published record: %+v", owner)
		}
		cancel()
		<-stopped
	})
}
