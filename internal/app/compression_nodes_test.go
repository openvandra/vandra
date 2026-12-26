package app

import (
	"context"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
)

// TestCompressedStateReachesAPeerWithout: a Node declaring its transcripts
// and large collections compressed serves them to a member device whether
// either side states compression or not, as devices before it do not.
func TestCompressedStateReachesAPeerWithout(t *testing.T) {
	for _, c := range []struct {
		name                string
		nodePlain, devPlain bool
	}{{"both", false, false}, {"device without", false, true}, {"node without", true, false}} {
		t.Run(c.name, func(t *testing.T) {
			p := newNodePair(t)
			f, _ := newMessagingFixture(t)
			f.send(sidA, "hello across versions")
			f.waitIdle(sidA)

			node, err := keywire.New(keywire.Config{Domain: Domain, App: "vandra", Network: p.network, Keypair: p.k1, Signer: p.s1, Roster: p.roster,
				Limits: keywire.DefaultLimits(), Extensions: []keywire.Extension{f.srv.Extension()}, DisableCompression: c.nodePlain})
			if err != nil {
				t.Fatal(err)
			}
			hs := httptest.NewServer(node)
			t.Cleanup(func() { _ = node.Close(); hs.Close() })
			if err := p.roster.Grant(p.s1, keywire.Grant{Kind: keywire.GrantNode, Name: "one", Endpoints: []string{"ws" + strings.TrimPrefix(hs.URL, "http")}}); err != nil {
				t.Fatal(err)
			}
			// The device is a member, as a phone or browser is.
			mk, _ := keywire.GenerateKeypair()
			if err := p.roster.Grant(p.s1, keywire.Grant{Kind: keywire.GrantMember, Noise: mk.Public, Name: "phone", Expires: time.Now().Add(time.Hour)}); err != nil {
				t.Fatal(err)
			}
			devState, err := state.Open(t.Context(), state.Options{Store: memStore()})
			if err != nil {
				t.Fatal(err)
			}
			dev, err := keywire.New(keywire.Config{Domain: Domain, App: "vandra", Network: p.network, Keypair: mk, Roster: p.roster,
				Limits: keywire.DefaultLimits(), Extensions: []keywire.Extension{devState.Extension()}, DisableCompression: c.devPlain})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = dev.Close() })
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			cl, err := state.NewClient(state.ForPeer(dev, p.k1.Public), state.ClientOptions{RequestTimeout: time.Second})
			if err != nil {
				t.Fatal(err)
			}
			for !dev.Connected(p.k1.Public) {
				if ctx.Err() != nil {
					t.Fatal("the device did not connect")
				}
				time.Sleep(time.Millisecond)
			}

			sub, err := cl.Subscribe(ctx, sessions, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = sub.Close() }()
			var ids []string
			for b := (state.Batch{}); !b.Synced; {
				if b, err = sub.Next(ctx); err != nil {
					t.Fatal(err)
				}
				for _, r := range b.Rows {
					ids = append(ids, r.ID)
				}
			}
			slices.Sort(ids)
			if strings.Join(ids, ",") != sidA+","+sidB {
				t.Fatalf("sessions: %v", ids)
			}
			logs, err := cl.SubscribeLog(ctx, transcript(sidA), state.LogFrom{})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = logs.Close() }()
			var all string
			for !strings.Contains(all, "hello across versions") {
				b, err := logs.Next(ctx)
				if err != nil {
					t.Fatalf("transcript %q: %v", all, err)
				}
				for _, e := range b.Entries {
					all += string(e)
				}
			}
		})
	}
}
