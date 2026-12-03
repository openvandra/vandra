package app

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/uri"
	"github.com/Bowl42/vandra/internal/apppb"
	"github.com/Bowl42/vandra/internal/bridge"
	"google.golang.org/protobuf/proto"
)

type exitReach struct{ reach ShareReach }

func (e exitReach) NetworkName() string    { return "Synthetic Exit" }
func (e exitReach) ShareReach() ShareReach { return e.reach }

type exitFixture struct {
	*fixture
	net         *keywire.Network
	pair        *nodePair
	offer       *apppb.ExitOffer
	private     ed25519.PrivateKey
	connections chan *keywire.Conn
	relayURL    string
	rawDone     chan struct{}
	rawCancel   context.CancelFunc
}

func exitHost(t *testing.T, entries ...*apppb.ExitEntry) *exitFixture {
	t.Helper()
	f, _ := newMessagingFixture(t, withBridges(t))
	f.app.mu.Lock()
	f.app.models["gate"] = []*apppb.Model{{Id: "synthetic-model", Name: "Synthetic Model"}, {Id: "claude-x", Name: "Synthetic Messages Model"}}
	f.app.mu.Unlock()
	signer := keywire.NewSigner([32]byte{71})
	network := keywire.GenesisNetwork(signer.Public(), Domain)
	roster, err := keywire.OpenRoster(network, keywire.MemoryRosterStore(), time.Now, Domain)
	if err != nil {
		t.Fatal(err)
	}
	hostKey, err := keywire.GenerateKeypair()
	if err != nil {
		t.Fatal(err)
	}
	if err := roster.Grant(signer, keywire.Grant{Kind: keywire.GrantOwnerAdd, Signing: signer.Public(), Noise: hostKey.Public, Name: "Synthetic Exit"}); err != nil {
		t.Fatal(err)
	}
	hostNode, _ := roster.NodeOf(hostKey.Public)
	pair := &nodePair{network: network, roster: roster, k1: hostKey, s1: signer, id1: hostNode}
	connections := make(chan *keywire.Conn, 16)
	ext := f.srv.Extension()
	connected := ext.Connected
	ext.Connected = func(c *keywire.Conn, dialer bool) {
		if connected != nil {
			connected(c, dialer)
		}
		select {
		case connections <- c:
		default:
		}
	}
	r, err := keywire.NewRelay(keywire.RelayConfig{Domain: Domain})
	if err != nil {
		t.Fatal(err)
	}
	relayServer := httptest.NewServer(r)
	relayURL := "ws" + strings.TrimPrefix(relayServer.URL, "http")
	t.Cleanup(func() { _ = r.Close(); relayServer.Close() })
	net, err := keywire.New(keywire.Config{Domain: Domain, App: "vandra", Network: pair.network, Keypair: pair.k1, Signer: pair.s1, Roster: pair.roster, Relays: func() []string { return []string{relayURL} }, Guests: f.app, AnonymousGuestsOnly: true, Limits: keywire.DefaultLimits(), Extensions: []keywire.Extension{ext}})
	if err != nil {
		t.Fatal(err)
	}
	rawDone := make(chan struct{})
	rawCtx, rawCancel := context.WithCancel(f.ctx)
	t.Cleanup(rawCancel)
	go func() { RefuseRawStreams(rawCtx, net); close(rawDone) }()
	server := httptest.NewServer(net)
	t.Cleanup(func() { f.stop(); _ = net.Close(); server.Close() })
	f.app.ShareTokens = net
	f.app.ShareNetwork = exitReach{ShareReach{Network: pair.network, NodeKey: pair.k1.Public, Endpoints: []string{server.URL}}}
	pub, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) == 0 {
		entries = []*apppb.ExitEntry{{Agent: "gate"}}
	}
	b, err := f.app.createExitOffer(f.ctx, &apppb.CreateExitOffer{Label: "Synthetic caller", Entries: entries, ExpiresMs: time.Now().Add(time.Hour).UnixMilli(), InviteKey: pub})
	if err != nil {
		t.Fatal(err)
	}
	offer := &apppb.ExitOffer{}
	if err := proto.Unmarshal(b, offer); err != nil {
		t.Fatal(err)
	}
	return &exitFixture{f, net, pair, offer, private, connections, relayURL, rawDone, rawCancel}
}
func (f *exitFixture) redeem(t *testing.T) (keywire.Keypair, []byte, keywire.Peer) {
	t.Helper()
	kp, err := keywire.GenerateKeypair()
	if err != nil {
		t.Fatal(err)
	}
	conn, err := dialExit(f.ctx, f.offer, kp, f.offer.Invite, f.private)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	share, err := conn.AcceptInvite(f.ctx, f.offer.Invite, f.private, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	token, err := keywire.VerifyToken(share, f.pair.network, time.Now(), Domain)
	if err != nil {
		t.Fatal(err)
	}
	return kp, share, keywire.Peer{Role: keywire.RoleGuest, Key: kp.Public, Guest: &keywire.GuestPeer{Share: token.Share, Grant: token.Grant, Anonymous: true}}
}
func (f *exitFixture) client(t *testing.T, kp keywire.Keypair, share []byte) *state.Client {
	t.Helper()
	conn, err := dialExit(f.ctx, f.offer, kp, share, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	cl, err := state.NewClient(conn, state.ClientOptions{RequestTimeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	return cl
}
func mustRefuseExit(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("unauthorized operation succeeded")
	}
}
func (f *exitFixture) change(t *testing.T, peer keywire.Peer, change func(*apppb.ExitGrant)) {
	t.Helper()
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		g, r, err := loadExitGrant(tx, hexShare(peer.Guest.Share))
		if err != nil {
			return err
		}
		change(g)
		return saveExitGrant(tx, g, r)
	}); err != nil {
		t.Fatal(err)
	}
}

func TestExitGuestPermissionsOnTransport(t *testing.T) {
	f := exitHost(t)
	kp, share, peer := f.redeem(t)
	cl := f.client(t, kp, share)
	if _, _, ok := f.pair.roster.Admit(kp.Public); ok {
		t.Fatal("grantee became a Network member")
	}
	list, err := cl.Query(f.ctx, enginesQuery, nil)
	if err != nil {
		t.Fatal(err)
	}
	engines := &apppb.Engines{}
	if err := proto.Unmarshal(list, engines); err != nil {
		t.Fatal(err)
	}
	if len(engines.Engines) != 1 || engines.Engines[0].Agent != "gate" || len(engines.Engines[0].Models) == 0 || len(engines.Engines[0].Providers) != 0 {
		t.Fatalf("unfiltered engines: %v", engines)
	}
	for _, query := range []string{listSessionsQuery, readSessionQuery, actQuery, releaseQuery, "providers.pull", "exits.shared", "share.files", "exit.offer", "exit.status", "unknown"} {
		t.Run(query, func(t *testing.T) { _, err := cl.Query(f.ctx, query, nil); mustRefuseExit(t, err) })
	}
	for _, command := range []string{"session.create", "request.answer", "share.send", "provider.save"} {
		err := cl.Command(f.ctx, [16]byte{1}, command, nil)
		mustRefuseExit(t, err)
	}
	for _, collection := range []string{"sessions", "providers", "exit-grants", "share/" + hexShare(peer.Guest.Share) + "/sessions"} {
		t.Run(collection, func(t *testing.T) {
			sub, err := cl.Subscribe(f.ctx, collection, nil)
			if err == nil {
				defer func() { _ = sub.Close() }()
				_, err = sub.Next(f.ctx)
			}
			mustRefuseExit(t, err)
		})
	}
	for _, channel := range []string{"terminal", "agent.signIn", "unknown"} {
		t.Run(channel, func(t *testing.T) { _, err := cl.OpenChannel(f.ctx, channel, nil); mustRefuseExit(t, err) })
	}
	for _, open := range []*apppb.EngineOpen{{Agent: "plain"}, {Agent: "nobody"}, {Agent: "gate", Provider: relay}, {Agent: "gate", Provider: onward}} {
		b, _ := proto.Marshal(open)
		denied, err := cl.OpenChannel(f.ctx, bridgeChannel, b)
		if err == nil {
			_, err = denied.Recv(f.ctx)
			_ = denied.Close()
		}
		mustRefuseExit(t, err)
	}
	head, _ := proto.Marshal(&apppb.EngineOpen{Agent: "gate", Session: "same-session"})
	ch, err := cl.OpenChannel(f.ctx, bridgeChannel, head)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ch.Close() }()
	turn, _ := proto.Marshal(&apppb.BridgeTurn{Items: []*apppb.BridgeItem{{Kind: &apppb.BridgeItem_User{User: "hello"}}}})
	if err := bridge.WriteChunked(f.ctx, ch, turn); err != nil {
		t.Fatal(err)
	}
	for {
		b, err := bridge.ReadChunked(f.ctx, ch, maxBridgeEvent)
		if err != nil {
			t.Fatal(err)
		}
		e := &apppb.BridgeEvent{}
		if err := proto.Unmarshal(b, e); err != nil {
			t.Fatal(err)
		}
		if e.GetText() != "" && !strings.Contains(e.GetText(), "exit:"+kp.Public.String()+":same-session") {
			t.Fatal("guest session was not namespaced")
		}
		if e.GetStop() != nil {
			break
		}
	}
	deadline := time.Now().Add(time.Second)
	for {
		var g *apppb.ExitGrant
		if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
			var err error
			g, _, err = loadExitGrant(tx, hexShare(peer.Guest.Share))
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if g.Turns == 1 && g.OutputTokens == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("usage missing: %v", g)
		}
		time.Sleep(time.Millisecond)
	}
	other, _ := keywire.GenerateKeypair()
	conn, err := dialExit(f.ctx, f.offer, other, share, nil)
	if conn != nil {
		_ = conn.Close()
	}
	mustRefuseExit(t, err)
	// This unshared anonymous connection may only redeem, never use state.
	conn, err = dialExit(f.ctx, f.offer, other, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	unknown, _ := state.NewClient(conn, state.ClientOptions{})
	_, err = unknown.Query(f.ctx, enginesQuery, nil)
	mustRefuseExit(t, err)
	// The caller advertises no extension. Even a legitimate host cannot query it.
	var hostConn *keywire.Conn
	select {
	case hostConn = <-f.connections:
	case <-time.After(time.Second):
		t.Fatal("host connection missing")
	}
	reverse, _ := state.NewClient(hostConn, state.ClientOptions{RequestTimeout: time.Second})
	_, err = reverse.Query(f.ctx, "sessions.list", nil)
	mustRefuseExit(t, err)
}

func TestExitOfferReplayExpiryAndRevocation(t *testing.T) {
	for _, why := range []string{"replayed", "expired", "revoked"} {
		t.Run(why, func(t *testing.T) {
			f := exitHost(t)
			_, _, peer := f.redeem(t)
			if why == "expired" {
				f.change(t, peer, func(g *apppb.ExitGrant) { g.RedeemByMs = 1; g.Caller = nil })
			}
			if why == "revoked" {
				f.change(t, peer, func(g *apppb.ExitGrant) { g.Revoked = true })
			}
			kp, _ := keywire.GenerateKeypair()
			conn, err := dialExit(f.ctx, f.offer, kp, f.offer.Invite, f.private)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = conn.Close() }()
			_, err = conn.AcceptInvite(f.ctx, f.offer.Invite, f.private, nil, nil)
			mustRefuseExit(t, err)
		})
	}
}

func TestExitRevocationAndExpiryCancelOpenTurns(t *testing.T) {
	for _, why := range []string{"revoke", "expire"} {
		t.Run(why, func(t *testing.T) {
			f := exitHost(t)
			kp, share, peer := f.redeem(t)
			cl := f.client(t, kp, share)
			if why == "expire" {
				f.change(t, peer, func(g *apppb.ExitGrant) { g.ExpiresMs = time.Now().Add(40 * time.Millisecond).UnixMilli() })
			}
			ctx, done, err := (exitAdapter{f.app}).Begin(f.ctx, peer, &apppb.EngineOpen{Agent: "gate"})
			if err != nil {
				t.Fatal(err)
			}
			defer done(nil)
			if why == "revoke" {
				b, _ := proto.Marshal(&apppb.RevokeExitGrant{Id: peer.Guest.Share[:]})
				_, err := (exitGrantQuery{f.app, "exit.revoke"}).Query(f.ctx, keywire.Peer{Role: keywire.RoleMember}, b)
				if err != nil {
					t.Fatal(err)
				}
			}
			select {
			case <-ctx.Done():
			case <-time.After(time.Second):
				t.Fatal("turn survived grant end")
			}
			if !errors.Is(ctx.Err(), context.Canceled) && !errors.Is(ctx.Err(), context.DeadlineExceeded) {
				t.Fatal(ctx.Err())
			}
			_, err = cl.Query(f.ctx, enginesQuery, nil)
			mustRefuseExit(t, err)
			_, _, ok := f.app.Admit(peer.Guest.Share, keywire.Grantee{ID: [32]byte(kp.Public), Anonymous: true})
			if ok {
				t.Fatal("ended grant reconnects")
			}
		})
	}
}

func TestExitCallerStoresPrivateIdentityOutsideState(t *testing.T) {
	f := exitHost(t)
	caller, _, _, _ := newNodeFixtures(t, withBridges(t))
	if err := caller.app.addExit(caller.ctx, &apppb.AddExit{Offer: f.offer, InvitePrivate: f.private}); err != nil {
		t.Fatal(err)
	}
	var e *apppb.Exit
	if err := caller.app.eachEntity(caller.ctx, exits, func(b []byte) { e = &apppb.Exit{}; _ = proto.Unmarshal(b, e) }); err != nil {
		t.Fatal(err)
	}
	if e == nil || len(e.Providers) != 1 {
		t.Fatalf("Exit missing: %v", e)
	}
	kp, err := caller.app.exitKey(e.Id)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(caller.app.exitKeyPath(e.Id))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("private key permissions: %v", info.Mode())
	}
	b, _ := proto.Marshal(e)
	if bytes.Contains(b, kp.Private[:]) {
		t.Fatal("private identity in state")
	}
	if _, _, ok := f.pair.roster.Admit(kp.Public); ok {
		t.Fatal("Exit became a member")
	}
	for _, session := range []string{sidA, sidA} {
		turn := &apppb.BridgeTurn{Conversation: session, Items: []*apppb.BridgeItem{{Kind: &apppb.BridgeItem_User{User: "hello"}}}}
		err := caller.app.answerBridge(caller.ctx, &apppb.Provider{ExitId: e.Id, Engine: "gate"}, session, turn, func(ev *apppb.BridgeEvent) error {
			if ev.GetText() == "" {
				return nil
			}
			network, node := caller.app.self()
			for _, secret := range []string{session, caller.app.sessionURI(session), uri.Network(network).String(), node.String()} {
				if strings.Contains(ev.GetText(), secret) {
					t.Fatalf("caller identity reached host: %s", ev.GetText())
				}
			}
			for _, opaque := range []string{exitConversation(kp, "session", caller.app.sessionURI(session)), exitConversation(kp, "conversation", session)} {
				if !strings.Contains(ev.GetText(), opaque) {
					t.Fatalf("host did not receive scoped identity: %s", ev.GetText())
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if turn.Conversation != session {
			t.Fatal("modified caller turn")
		}
	}
	id := e.Providers[0].Id
	status, body := caller.ask(id, caller.bridgeKey(id), "cross-network")
	if status != 200 || !strings.Contains(body, "cross-network") {
		t.Fatalf("bridge failed: %d %s", status, body)
	}
}

func (f *exitFixture) offerFor(t *testing.T, entries ...*apppb.ExitEntry) *apppb.ExitOffer {
	t.Helper()
	b, err := f.app.createExitOffer(f.ctx, &apppb.CreateExitOffer{Label: "Synthetic caller", Entries: entries, ExpiresMs: time.Now().Add(time.Hour).UnixMilli(), InviteKey: f.private[32:]})
	if err != nil {
		t.Fatal(err)
	}
	o := &apppb.ExitOffer{}
	if err := proto.Unmarshal(b, o); err != nil {
		t.Fatal(err)
	}
	return o
}

func TestExitProviderAllowanceAndNoChaining(t *testing.T) {
	f := exitHost(t)
	f.must("provider.save", &apppb.SaveProvider{Id: relay, Name: "Synthetic Provider", Kind: apppb.ProviderKind_PROVIDER_KIND_ENDPOINT, Target: manualTarget("https://model.example.test", apppb.BaseMode_BASE_MODE_CHECKED), Dialects: []string{"anthropic.messages"}, Secret: relaySecret})
	f.must("provider.save", &apppb.SaveProvider{Id: onward, Name: "Synthetic Bridge", Kind: apppb.ProviderKind_PROVIDER_KIND_BRIDGE, Node: f.pair.id1.String(), Engine: "gate"})
	for _, entry := range []*apppb.ExitEntry{{Agent: "missing"}, {Agent: "gate", Provider: onward}, {Agent: "gate", Provider: account}} {
		_, err := f.app.createExitOffer(f.ctx, &apppb.CreateExitOffer{Label: "Synthetic caller", Entries: []*apppb.ExitEntry{entry}, ExpiresMs: time.Now().Add(time.Hour).UnixMilli(), InviteKey: f.private[32:]})
		mustRefuseExit(t, err)
	}
	f.offer = f.offerFor(t, &apppb.ExitEntry{Agent: "gate", Provider: relay})
	kp, share, peer := f.redeem(t)
	cl := f.client(t, kp, share)
	b, err := cl.Query(f.ctx, enginesQuery, nil)
	if err != nil {
		t.Fatal(err)
	}
	list := &apppb.Engines{}
	if err := proto.Unmarshal(b, list); err != nil {
		t.Fatal(err)
	}
	if len(list.Engines) != 1 || len(list.Engines[0].Models) != 0 || len(list.Engines[0].Providers) != 1 || list.Engines[0].Providers[0].Id != relay || bytes.Contains(b, []byte(relaySecret)) {
		t.Fatalf("provider grant leaked: %v", list)
	}
	if err := f.app.checkExitPeer(f.ctx, peer, &apppb.EngineOpen{Agent: "gate", Provider: relay}); err != nil {
		t.Fatal(err)
	}
	seen := false
	err = exchangeBridge(f.ctx, cl, &apppb.EngineOpen{Agent: "gate", Provider: relay, Session: "synthetic"}, func(context.Context) (*apppb.BridgeSeed, error) { return &apppb.BridgeSeed{Agent: "synthetic"}, nil }, &apppb.BridgeTurn{Items: []*apppb.BridgeItem{{Kind: &apppb.BridgeItem_User{User: "seed"}}}}, func(e *apppb.BridgeEvent) error {
		if strings.Contains(e.GetText(), "seeded by synthetic") && strings.Contains(e.GetText(), "with "+relay) {
			seen = true
		}
		return nil
	}, func(err error) error { return err })
	if err != nil || !seen {
		t.Fatalf("granted provider or seed failed: %v", err)
	}

	mustRefuseExit(t, f.app.checkExitPeer(f.ctx, peer, &apppb.EngineOpen{Agent: "gate"}))
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		p, err := loadProvider(tx, relay)
		if err != nil {
			return err
		}
		p.Kind = apppb.ProviderKind_PROVIDER_KIND_BRIDGE
		return putMessage(tx, providers, relay, p)
	}); err != nil {
		t.Fatal(err)
	}
	mustRefuseExit(t, f.app.checkExitPeer(f.ctx, peer, &apppb.EngineOpen{Agent: "gate", Provider: relay}))
	head, _ := proto.Marshal(&apppb.EngineOpen{Agent: "gate", Provider: relay})
	ch, err := cl.OpenChannel(f.ctx, bridgeChannel, head)
	if err == nil {
		_, err = ch.Recv(f.ctx)
		_ = ch.Close()
	}
	mustRefuseExit(t, err)
}

func TestExitPendingOfferExpiryAndIdentityRefusals(t *testing.T) {
	for _, why := range []string{"expiry", "revoked", "network identity", "wrong invite key", "wrong grant", "zero key"} {
		t.Run(why, func(t *testing.T) {
			f := exitHost(t)
			token, err := keywire.VerifyToken(f.offer.Invite, f.pair.network, time.Now(), Domain)
			if err != nil {
				t.Fatal(err)
			}
			key, _ := keywire.GenerateKeypair()
			q := keywire.AcceptRequest{Share: token.Share, InviteKey: token.InviteKey, Grant: token.Grant, Device: key.Public, Grantee: keywire.Grantee{ID: [32]byte(key.Public), Anonymous: true}}
			if why == "expiry" || why == "revoked" {
				if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
					g, r, err := loadExitGrant(tx, hexShare(token.Share))
					if err != nil {
						return err
					}
					if why == "expiry" {
						g.RedeemByMs = 1
					} else {
						g.Revoked = true
					}
					return saveExitGrant(tx, g, r)
				}); err != nil {
					t.Fatal(err)
				}
			}
			switch why {
			case "network identity":
				q.Grantee.Anonymous = false
			case "wrong invite key":
				q.InviteKey = bytes.Repeat([]byte{1}, 32)
			case "wrong grant":
				q.Grant = []byte("forged")
			case "zero key":
				q.Grantee.ID = [32]byte{}
			}
			_, err = f.app.Accept(f.ctx, q)
			mustRefuseExit(t, err)
		})
	}
}

func TestExitGuestCannotUseASessionShare(t *testing.T) {
	f := exitHost(t)
	_, _, peer := f.redeem(t)
	unknown := peer
	unknown.Key = keywire.Key{99}
	mustRefuseExit(t, f.app.checkExitPeer(f.ctx, unknown, nil))
	wrong := peer
	guest := *peer.Guest
	guest.Share = [16]byte{99}
	wrong.Guest = &guest
	mustRefuseExit(t, f.app.checkExitPeer(f.ctx, wrong, nil))
	wrong = peer
	guest = *peer.Guest
	guest.Anonymous = false
	wrong.Guest = &guest
	mustRefuseExit(t, f.app.checkExitPeer(f.ctx, wrong, nil))
	f.must("agent.own", &apppb.SetOwnConfiguration{Agent: "gate", Off: true})
	mustRefuseExit(t, f.app.checkExitPeer(f.ctx, peer, &apppb.EngineOpen{Agent: "gate"}))
}

func TestExitRelayRedemptionAndDiscovery(t *testing.T) {
	f := exitHost(t)
	f.eventually("Exit registers at relay", func() bool {
		for _, r := range f.net.RelayStatus() {
			if r.Connected {
				return true
			}
		}
		return false
	})
	f.offer.Endpoints = nil
	f.offer.Relays = []string{f.relayURL}
	kp, share, _ := f.redeem(t)
	cl := f.client(t, kp, share)
	b, err := cl.Query(f.ctx, enginesQuery, nil)
	if err != nil || len(b) == 0 {
		t.Fatalf("relay discovery failed: %v", err)
	}
}

func TestExitConfigSyncAndRemovalStayWithinCallerNetwork(t *testing.T) {
	host := exitHost(t)
	one, two, oneNodes, twoNodes := newNodeFixtures(t, withBridges(t))
	if err := one.app.addExit(one.ctx, &apppb.AddExit{Offer: host.offer, InvitePrivate: host.private}); err != nil {
		t.Fatal(err)
	}
	peer := keywire.Peer{Role: keywire.RoleOwner, Node: twoNodes.self}
	b, err := one.app.sharedExits(one.ctx, peer)
	if err != nil {
		t.Fatal(err)
	}
	all := &apppb.SharedExits{}
	if err := proto.Unmarshal(b, all); err != nil {
		t.Fatal(err)
	}
	if len(all.Exits) != 1 || len(all.Exits[0].PrivateKey) != 32 {
		t.Fatal("Node sync omitted Exit identity")
	}
	saved := all.Exits[0]
	if err := two.app.mergeExit(two.ctx, saved); err != nil {
		t.Fatal(err)
	}
	kp1, err := one.app.exitKey(saved.Exit.Id)
	if err != nil {
		t.Fatal(err)
	}
	kp2, err := two.app.exitKey(saved.Exit.Id)
	if err != nil {
		t.Fatal(err)
	}
	if kp1 != kp2 {
		t.Fatal("caller Nodes did not share per-grant identity")
	}
	if oneNodes.network == host.pair.network {
		t.Fatal("fixture Networks are not isolated")
	}
	for _, kp := range []keywire.Keypair{kp1, kp2} {
		if _, _, ok := host.pair.roster.Admit(kp.Public); ok {
			t.Fatal("caller became a host member")
		}
	}
	_, err = one.app.sharedExits(one.ctx, keywire.Peer{Role: keywire.RoleOwner, Node: host.pair.id1})
	mustRefuseExit(t, err)
	_, err = one.app.sharedExits(one.ctx, keywire.Peer{Role: keywire.RoleMember})
	mustRefuseExit(t, err)
	_, err = one.app.sharedExits(one.ctx, keywire.Peer{Role: keywire.RoleGuest})
	mustRefuseExit(t, err)
	req, _ := proto.Marshal(&apppb.RemoveExit{Id: saved.Exit.Id})
	_, err = (exitQuery{one.app, "exit.remove"}).Query(one.ctx, keywire.Peer{Role: keywire.RoleMember}, req)
	if err != nil {
		t.Fatal(err)
	}
	b, err = one.app.sharedExits(one.ctx, peer)
	if err != nil {
		t.Fatal(err)
	}
	if err := proto.Unmarshal(b, all); err != nil {
		t.Fatal(err)
	}
	if !all.Exits[0].Exit.Removed || len(all.Exits[0].PrivateKey) != 0 {
		t.Fatal("removal retained an identity")
	}
	if err := two.app.mergeExit(two.ctx, all.Exits[0]); err != nil {
		t.Fatal(err)
	}
	if err := two.app.mergeExit(two.ctx, saved); err != nil {
		t.Fatal(err)
	}
	if _, err := two.app.exitKey(saved.Exit.Id); !os.IsNotExist(err) {
		t.Fatalf("removed identity remains: %v", err)
	}
	if err := two.srv.Update(two.ctx, func(tx state.Tx) error {
		e, err := loadExit(tx, saved.Exit.Id)
		if err != nil {
			return err
		}
		if !e.Removed {
			t.Fatal("stale config resurrected Exit")
		}
		_, err = loadProvider(tx, e.Providers[0].Id)
		if !isNotFound(err) {
			t.Fatal("removed provider remains")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestExitActiveTurnBound(t *testing.T) {
	f := exitHost(t)
	_, _, peer := f.redeem(t)
	for range 64 {
		_, finish, err := (exitAdapter{f.app}).Begin(f.ctx, peer, &apppb.EngineOpen{Agent: "gate"})
		if err != nil {
			t.Fatal(err)
		}
		defer finish(nil)
	}
	_, _, err := (exitAdapter{f.app}).Begin(f.ctx, peer, &apppb.EngineOpen{Agent: "gate"})
	mustRefuseExit(t, err)
}

func TestExitRemovedConfigValidatesProviderReferences(t *testing.T) {
	f := exitHost(t)
	for _, entries := range [][]*apppb.ExitProvider{{nil}, {{Id: relay, Agent: "gate"}}} {
		err := f.app.mergeExit(f.ctx, &apppb.SharedExit{Exit: &apppb.Exit{Id: relay, ChangedMs: time.Now().UnixMilli(), Removed: true, Providers: entries}})
		mustRefuseExit(t, err)
	}
}

func TestExitOfferRequiresBoundedCallerLabel(t *testing.T) {
	f := exitHost(t)
	for _, label := range []string{"", "  ", strings.Repeat("x", 65), "Alice\n"} {
		_, err := f.app.createExitOffer(f.ctx, &apppb.CreateExitOffer{Label: label, Entries: []*apppb.ExitEntry{{Agent: "gate"}}, ExpiresMs: time.Now().Add(time.Hour).UnixMilli(), InviteKey: f.private[32:]})
		mustRefuseExit(t, err)
	}
}

func TestExitCancelledTurnReleasesSlot(t *testing.T) {
	f := exitHost(t)
	_, _, peer := f.redeem(t)
	ctx, cancel := context.WithCancel(f.ctx)
	_, finish, err := (exitAdapter{f.app}).Begin(ctx, peer, &apppb.EngineOpen{Agent: "gate"})
	if err != nil {
		t.Fatal(err)
	}
	for range 63 {
		_, done, err := (exitAdapter{f.app}).Begin(f.ctx, peer, &apppb.EngineOpen{Agent: "gate"})
		if err != nil {
			t.Fatal(err)
		}
		defer done(nil)
	}
	_, _, err = (exitAdapter{f.app}).Begin(f.ctx, peer, &apppb.EngineOpen{Agent: "gate"})
	mustRefuseExit(t, err)
	cancel()
	finish(nil)
	_, done, err := (exitAdapter{f.app}).Begin(f.ctx, peer, &apppb.EngineOpen{Agent: "gate"})
	if err != nil {
		t.Fatal("cancelled slot not recovered", err)
	}
	done(nil)
}
