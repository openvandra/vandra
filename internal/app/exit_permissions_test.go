package app

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/exit"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/bridge"
	"google.golang.org/protobuf/proto"
)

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
	host        *fixtureExitHost
	hostDir     string
	web         *httptest.Server
	nextOffer   int
	// down has the Exit's endpoint turn every connection away, as while
	// its Node restarts.
	down *atomic.Bool
}

func exitHost(t *testing.T, entries ...*apppb.ExitEntry) *exitFixture {
	t.Helper()
	return exitHostWithRelays(t, nil, entries...)
}

func exitHostWithRelays(t *testing.T, extra []string, entries ...*apppb.ExitEntry) *exitFixture {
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
	hostDir := t.TempDir()
	host := &fixtureExitHost{}
	active, err := exit.OpenHost(hostDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := active.SetName("Synthetic Exit"); err != nil {
		t.Fatal(err)
	}
	host.current.Store(active)
	server := f.app.exitServer()
	server.Grants = host
	active.Server = server
	active.Server.Engines = fixtureExitEngines{exitAdapter{f.app}}
	active.Server.HideEngineErrors = active.HidesEngineErrors
	srv, err := state.Open(f.ctx, state.Options{Store: memStore(), Authorize: host.Authorize})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	if err := srv.HandleQuery(enginesQuery, exit.Lister{Server: active.Server}, state.Guests); err != nil {
		t.Fatal(err)
	}
	if err := srv.HandleChannel(bridgeChannel, active.Server.ServeRemote, state.Guests); err != nil {
		t.Fatal(err)
	}
	if err := srv.HandleChannel(resumeChannel, active.Server.ServeResume, state.Guests); err != nil {
		t.Fatal(err)
	}
	if err := srv.HandleQuery("exit.addresses", exit.ReachQuery{Host: active}, state.Guests); err != nil {
		t.Fatal(err)
	}
	if err := srv.HandleQuery("exit.renew", exit.ShareQuery{Host: active}, state.Guests); err != nil {
		t.Fatal(err)
	}
	ext := srv.Extension()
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
	net, err := keywire.New(keywire.Config{Domain: Domain, App: "vandra", Network: pair.network, Keypair: pair.k1, Signer: pair.s1, Roster: pair.roster, Relays: func() []string { return append([]string{relayURL}, extra...) }, Guests: host, AnonymousGuestsOnly: true, Limits: keywire.DefaultLimits(), Extensions: []keywire.Extension{ext}})
	if err != nil {
		t.Fatal(err)
	}
	rawDone := make(chan struct{})
	rawCtx, rawCancel := context.WithCancel(f.ctx)
	t.Cleanup(rawCancel)
	go func() { RefuseRawStreams(rawCtx, net); close(rawDone) }()
	down := new(atomic.Bool)
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down.Load() {
			http.Error(w, "restarting", http.StatusServiceUnavailable)
			return
		}
		net.ServeHTTP(w, r)
	}))
	t.Cleanup(func() {
		host.current.Load().StopTurns()
		f.stop()
		_ = net.Close()
		web.Close()
	})
	active.Bind(net)
	active.Reach = func() (*apppb.ExitOffer, error) {
		return &apppb.ExitOffer{Network: pair.network[:], HostKey: pair.k1.Public[:], Endpoints: []string{web.URL}, Name: "Exit"}, nil
	}
	if len(entries) == 0 {
		entries = []*apppb.ExitEntry{{Agent: "gate"}}
	}
	result := &exitFixture{fixture: f, net: net, pair: pair, connections: connections, relayURL: relayURL, rawDone: rawDone, rawCancel: rawCancel, host: host, hostDir: hostDir, web: web, down: down}
	result.offer = result.offerFor(t, entries...)
	return result
}

func (f *exitFixture) redeem(t *testing.T) (keywire.Keypair, []byte, keywire.Peer) {
	t.Helper()
	kp, err := keywire.GenerateKeypair()
	if err != nil {
		t.Fatal(err)
	}
	conn, err := dialExit(f.ctx, f.offer, kp, f.offer.Invite, f.private, f.dialAddresses(t))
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
	conn, err := dialExit(f.ctx, f.offer, kp, share, nil, f.dialAddresses(t))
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
	current := f.host.current.Load()
	for _, g := range current.Grants() {
		if string(g.Id) != string(peer.Guest.Share[:]) {
			continue
		}
		change(g)
		if g.Revoked {
			if err := current.Revoke(hexShare(peer.Guest.Share)); err != nil {
				t.Fatal(err)
			}
			return
		}
		current.StopTurns()
		path := filepath.Join(f.hostDir, "grants.json")
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		records := map[string]*struct {
			Grant     *apppb.ExitGrant
			InviteKey []byte
			Spent     bool
		}{}
		if err := json.Unmarshal(b, &records); err != nil {
			t.Fatal(err)
		}
		row := records[hexShare(peer.Guest.Share)]
		row.Grant = g
		if len(g.Caller) == 0 {
			row.Spent = false
		}
		b, err = json.Marshal(records)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
		replacement, err := exit.OpenHost(f.hostDir)
		if err != nil {
			t.Fatal(err)
		}
		replacement.Server, replacement.Reach = current.Server, current.Reach
		if err := replacement.SetName(current.Name()); err != nil {
			t.Fatal(err)
		}
		replacement.Bind(f.net)
		f.host.current.Store(replacement)
		return
	}
	t.Fatal("missing grant")
}

func (f *exitFixture) createExitOffer(ctx context.Context, q *apppb.CreateExitOffer) ([]byte, error) {
	label := q.Label
	if label == "Synthetic caller" {
		f.nextOffer++
		label = fmt.Sprintf("Synthetic caller %d", f.nextOffer)
	}
	code, err := f.host.current.Load().Offer(ctx, label, q.Entries, 1)
	if err != nil {
		return nil, err
	}
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(code, "vandra-exit:"))
	if err != nil {
		return nil, err
	}
	add := &apppb.AddExit{}
	if err := proto.Unmarshal(b, add); err != nil {
		return nil, err
	}
	f.private = add.InvitePrivate
	return proto.Marshal(add.Offer)
}

func (f *exitFixture) checkExitPeer(_ context.Context, peer keywire.Peer, open *apppb.EngineOpen) error {
	if open == nil {
		return f.host.Peer(peer)
	}
	return f.host.Open(peer, open)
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
	for _, query := range []string{listSessionsQuery, readSessionQuery, actQuery, "provider.pull", "exit.shared", filesQuery, changesQuery, "exit.status", "unknown"} {
		t.Run(query, func(t *testing.T) { _, err := cl.Query(f.ctx, query, nil); mustRefuseExit(t, err) })
	}
	for i, command := range []string{"session.create", "session.send", "request.answer", "provider.save", releaseQuery, "exit.offer"} {
		err := cl.Command(f.ctx, [16]byte{byte(i + 1)}, command, nil)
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
		for _, row := range f.host.current.Load().Grants() {
			if string(row.Id) == string(peer.Guest.Share[:]) {
				g = row
			}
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
	conn, err := dialExit(f.ctx, f.offer, other, share, nil, f.dialAddresses(t))
	if conn != nil {
		_ = conn.Close()
	}
	mustRefuseExit(t, err)
	// This unshared anonymous connection may only redeem, never use state.
	conn, err = dialExit(f.ctx, f.offer, other, nil, nil, f.dialAddresses(t))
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
	_, err = reverse.Query(f.ctx, "session.list", nil)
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
			conn, err := dialExit(f.ctx, f.offer, kp, f.offer.Invite, f.private, f.dialAddresses(t))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = conn.Close() }()
			_, err = conn.AcceptInvite(f.ctx, f.offer.Invite, f.private, nil, nil)
			mustRefuseExit(t, err)
		})
	}
}

func TestExitCallerStoresPrivateIdentityOutsideState(t *testing.T) {
	f := exitHost(t)
	caller, _, _, _ := newNodeFixtures(t, withBridges(t))
	if _, err := caller.app.addExit(caller.ctx, &apppb.AddExit{Offer: f.offer, InvitePrivate: f.private}, f.dialAddresses(t)); err != nil {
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
	b, err := f.createExitOffer(f.ctx, &apppb.CreateExitOffer{Label: "Synthetic caller", Entries: entries, ExpiresMs: time.Now().Add(time.Hour).UnixMilli()})
	if err != nil {
		t.Fatal(err)
	}
	o := &apppb.ExitOffer{}
	if err := proto.Unmarshal(b, o); err != nil {
		t.Fatal(err)
	}
	return o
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
				f.change(t, keywire.Peer{Guest: &keywire.GuestPeer{Share: token.Share}}, func(g *apppb.ExitGrant) {
					if why == "expiry" {
						g.RedeemByMs = 1
					} else {
						g.Revoked = true
					}
				})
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
			_, err = f.host.Accept(f.ctx, q)
			mustRefuseExit(t, err)
		})
	}
}

func TestExitGuestCannotUseASessionShare(t *testing.T) {
	f := exitHost(t)
	_, _, peer := f.redeem(t)
	unknown := peer
	unknown.Key = keywire.Key{99}
	mustRefuseExit(t, f.checkExitPeer(f.ctx, unknown, nil))
	wrong := peer
	guest := *peer.Guest
	guest.Share = [16]byte{99}
	wrong.Guest = &guest
	mustRefuseExit(t, f.checkExitPeer(f.ctx, wrong, nil))
	wrong = peer
	guest = *peer.Guest
	guest.Anonymous = false
	wrong.Guest = &guest
	mustRefuseExit(t, f.checkExitPeer(f.ctx, wrong, nil))
	f.must("agent.setOwn", &apppb.SetAgentOwn{Agent: "gate", Off: proto.Bool(true)})
	_, _, err := f.host.current.Load().Server.Resolve(f.ctx, "gate", "")
	mustRefuseExit(t, err)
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
	if _, err := one.app.addExit(one.ctx, &apppb.AddExit{Offer: host.offer, InvitePrivate: host.private}, host.dialAddresses(t)); err != nil {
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
	root, err := two.app.readSealRoot(saved.Exit.Id)
	if err != nil || len(saved.SealRoot) != 32 || !bytes.Equal(root, saved.SealRoot) || bytes.Equal(root, saved.PrivateKey) {
		t.Fatal("independent seal root not shared")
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
	if !all.Exits[0].Exit.Removed || len(all.Exits[0].PrivateKey) != 0 || len(all.Exits[0].SealRoot) != 0 {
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
		_, finish, err := f.host.Begin(f.ctx, peer, &apppb.EngineOpen{Agent: "gate"})
		if err != nil {
			t.Fatal(err)
		}
		defer finish(nil)
	}
	_, _, err := f.host.Begin(f.ctx, peer, &apppb.EngineOpen{Agent: "gate"})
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
		_, err := f.createExitOffer(f.ctx, &apppb.CreateExitOffer{Label: label, Entries: []*apppb.ExitEntry{{Agent: "gate"}}, ExpiresMs: time.Now().Add(time.Hour).UnixMilli()})
		mustRefuseExit(t, err)
	}
}

func TestExitCancelledTurnReleasesSlot(t *testing.T) {
	f := exitHost(t)
	_, _, peer := f.redeem(t)
	ctx, cancel := context.WithCancel(f.ctx)
	_, finish, err := f.host.Begin(ctx, peer, &apppb.EngineOpen{Agent: "gate"})
	if err != nil {
		t.Fatal(err)
	}
	for range 63 {
		_, done, err := f.host.Begin(f.ctx, peer, &apppb.EngineOpen{Agent: "gate"})
		if err != nil {
			t.Fatal(err)
		}
		defer done(nil)
	}
	_, _, err = f.host.Begin(f.ctx, peer, &apppb.EngineOpen{Agent: "gate"})
	mustRefuseExit(t, err)
	cancel()
	finish(nil)
	_, done, err := f.host.Begin(f.ctx, peer, &apppb.EngineOpen{Agent: "gate"})
	if err != nil {
		t.Fatal("cancelled slot not recovered", err)
	}
	done(nil)
}

func TestExitGrantCannotReachNodeServer(t *testing.T) {
	host := exitHost(t)
	kp, token, peer := host.redeem(t)
	node, _ := newMessagingFixture(t, withBridges(t))
	pair := newNodePair(t)
	net, err := keywire.New(keywire.Config{Domain: Domain, App: "vandra", Network: pair.network, Keypair: pair.k1, Signer: pair.s1, Roster: pair.roster, Guests: node.app, AnonymousGuestsOnly: true, Extensions: []keywire.Extension{node.srv.Extension()}})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(net)
	defer func() { node.stop(); _ = net.Close(); server.Close() }()
	ctx, cancel := context.WithTimeout(node.ctx, 3*time.Second)
	defer cancel()
	conn, err := keywire.DialAnonymous(ctx, "vandra", "ws"+strings.TrimPrefix(server.URL, "http"), pair.network, pair.k1.Public, kp, token, Domain)
	if err == nil {
		defer func() { _ = conn.Close() }()
		cl, err := state.NewClient(conn, state.ClientOptions{})
		if err == nil {
			if _, err := cl.Query(ctx, enginesQuery, nil); err == nil {
				t.Fatal("Exit grant reached Node engines")
			}
		}
	}
	if _, _, ok := node.app.Admit(peer.Guest.Share, keywire.Grantee{ID: [32]byte(kp.Public), Anonymous: true}); ok {
		t.Fatal("Node admitted Exit grantee")
	}
	if err := (exitAdapter{node.app}).Peer(peer); err == nil {
		t.Fatal("Node bridge accepted Exit grantee")
	}
}
