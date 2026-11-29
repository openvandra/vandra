package app

import (
	"bytes"
	"path/filepath"
	"testing"

	"github.com/Bowl42/keywire/go/state"
)

func TestOnlyTheNetworksNodesLearnTheToken(t *testing.T) {
	one, two, _, _ := newNodeFixtures(t, func(a *App) {
		a.Relays = &testRelays{}
		a.Cloudflare, a.CloudflareFile = &fakeDeployer{}, filepath.Join(t.TempDir(), "cloudflare.json")
	})
	keepToken(t, two.app)
	one.eventually("one takes the token", func() bool { return one.app.heldCloudflare().live() })
	for name, peer := range outsiders() {
		for query, src := range map[string]state.QuerySource{
			sharedCloudflareQuery:  cloudflareSharer{two.app},
			cloudflareChangedQuery: cloudflareTold{two.app},
		} {
			b, err := src.Query(two.ctx, peer, nil)
			refusedAs(t, "forbidden", err)
			if bytes.Contains(b, []byte(testToken)) || bytes.Contains([]byte(err.Error()), []byte(testToken)) {
				t.Errorf("%s asking %s got the token", name, query)
			}
		}
	}
}
