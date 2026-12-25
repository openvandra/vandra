package app

import (
	"context"
	"strings"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
)

func TestExitSharedAndRedemptionRejectHostIdentities(t *testing.T) {
	for _, mode := range []string{"temporary device", "unlisted Node"} {
		t.Run(mode, func(t *testing.T) {
			f := exitHost(t)
			kp, _ := keywire.GenerateKeypair()
			signer := keywire.NewSigner([32]byte{93})
			grant := keywire.Grant{Kind: keywire.GrantOwnerAdd, Noise: kp.Public, Signing: signer.Public(), Name: "Synthetic Node"}
			if mode == "temporary device" {
				grant = keywire.Grant{Kind: keywire.GrantMember, Noise: kp.Public, Name: "Synthetic temporary device", Temporary: true, Expires: time.Now().Add(time.Hour)}
			}
			if err := f.pair.roster.Grant(f.pair.s1, grant); err != nil {
				t.Fatal(err)
			}
			clientState, err := state.Open(f.ctx, state.Options{Store: memStore()})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = clientState.Close() }()
			ext := clientState.Extension()
			n, err := keywire.New(keywire.Config{Domain: Domain, App: "vandra", Network: f.pair.network, Keypair: kp, Signer: signer, Roster: f.pair.roster, Extensions: []keywire.Extension{ext}})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = n.Close() }()
			at := "ws" + strings.TrimPrefix(f.offer.Endpoints[0], "http")
			c, err := n.DialGuest(f.ctx, at, f.pair.network, f.pair.k1.Public, nil)
			if err == nil {
				_, err = c.AcceptInvite(f.ctx, f.offer.Invite, f.private, nil, nil)
				_ = c.Close()
			}
			mustRefuseExit(t, err)
			if err := n.Connect(f.ctx, at, f.pair.k1.Public); err != nil {
				t.Fatal(err)
			}
			cl, err := state.NewClient(state.ForPeer(n, f.pair.k1.Public), state.ClientOptions{})
			if err != nil {
				t.Fatal(err)
			}
			_, err = cl.Query(f.ctx, "exit.shared", nil)
			mustRefuseExit(t, err)
		})
	}
}

func TestExitForeignNodeCannotReadSharedIdentity(t *testing.T) {
	f := exitHost(t)
	p := newNodePair(t)
	n, err := keywire.New(keywire.Config{Domain: Domain, App: "vandra", Network: p.network, Keypair: p.k1, Signer: p.s1, Roster: p.roster})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = n.Close() }()
	at := "ws" + strings.TrimPrefix(f.offer.Endpoints[0], "http")
	ctx, cancel := context.WithTimeout(f.ctx, time.Second)
	defer cancel()
	c, err := n.DialGuest(ctx, at, f.pair.network, f.pair.k1.Public, nil)
	if err == nil {
		defer func() { _ = c.Close() }()
		cl, e := state.NewClient(c, state.ClientOptions{})
		if e != nil {
			t.Fatal(e)
		}
		_, err = cl.Query(ctx, "exit.shared", nil)
	}
	mustRefuseExit(t, err)
}
