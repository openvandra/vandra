package node

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/nodekit"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/bridge"
	"github.com/openvandra/vandra/internal/exit"
	"google.golang.org/protobuf/proto"
)

// The supervised test process has no native agents or accounts.
func init() {
	if len(os.Args) < 3 || os.Args[1] != "exit" || os.Args[2] != "--node-hosted" {
		return
	}
	if os.Getenv("VANDRA_SYNTHETIC_SECRET") != "" {
		os.Exit(2)
	}
	var dir string
	for i, arg := range os.Args {
		if arg == "--dir" {
			dir = os.Args[i+1]
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { _, _ = io.Copy(io.Discard, os.Stdin); cancel() }()
	e := standaloneEngine{Providers: fixtureExitProviders{dir: dir}, entered: make(chan struct{}), ended: make(chan struct{})}
	err := RunExit(ctx, ExitConfig{Dir: dir, NodeHosted: true, Listen: "127.0.0.1:0", Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Start: func(context.Context) (ExitServices, error) {
		if mode, err := os.ReadFile(filepath.Join(dir, "shutdown-mode")); err == nil {
			return shutdownTestServices(dir, string(mode), e)
		}
		return ExitServices{Server: exit.Server{Engines: e, Providers: e, Catalog: e, Limits: e}, Status: func(context.Context) (string, error) {
			if os.Getenv("CLAUDE_CONFIG_DIR") != "/synthetic/claude" || os.Getenv("CODEX_HOME") != "/synthetic/codex" {
				return "wrong native home", nil
			}
			return fmt.Sprintf(`{"nativeToken":%t}`, os.Getenv("CLAUDE_CODE_OAUTH_TOKEN") == "synthetic-native-token"), nil
		}, Policy: func([]exit.LendingPolicy) error { return nil }, Close: func() {}}, nil
	}})
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

func TestHostedExitIsolationAndRestart(t *testing.T) {
	t.Setenv("VANDRA_SYNTHETIC_SECRET", "must-not-reach-child")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "synthetic-native-token")
	dir, err := os.MkdirTemp("", "host-exit-")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	parent, err := loadIdentityFor(dir, nodekit.Self{Name: "Synthetic Node"})
	if err != nil {
		t.Fatal(err)
	}
	child := filepath.Join(dir, "exit")
	if err := os.MkdirAll(filepath.Join(child, "keys"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := writeFile(filepath.Join(child, "providers.json"), []byte("[]")); err != nil {
		t.Fatal(err)
	}
	// A standalone Exit's relays, kept in the same directory, are not the Node's.
	if err := saveRelays(child, app.SharedRelays{URLs: []string{"ws://127.0.0.1:1/standalone"}}); err != nil {
		t.Fatal(err)
	}
	relays, err := newRelaysManager(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	exe, _ := os.Executable()
	h := &hostedExit{
		env: []string{"CLAUDE_CONFIG_DIR=/synthetic/claude", "CODEX_HOME=/synthetic/codex"},
		dir: child, exe: exe, relays: relays.URLs, relaysMoved: make(chan struct{}, 1), name: func() string { return "Synthetic Node" },
	}
	relays.changed = func([]string) { h.relaysChanged() }
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	defer func() { _ = h.SetEnabled(context.Background(), false) }()
	if err := h.SetEnabled(ctx, true); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(dir, "source-key")
	if err := os.WriteFile(secret, []byte("synthetic-key"), 0600); err != nil {
		t.Fatal(err)
	}
	const providerID = "aaaaaaaaaaaaaaaaaaaaaaaaaa"
	providers := []app.ExitProvider{{Agent: "synthetic", Provider: app.Provider{ID: providerID, SecretFile: secret}}}
	expiry := time.Now().Add(time.Hour).UnixMilli()
	code, err := h.Offer(ctx, &apppb.CreateExitOffer{Label: "Lent engines", Entries: []*apppb.ExitEntry{{Agent: "synthetic", Provider: providerID}}, ExpiresMs: expiry}, providers)
	if err != nil {
		t.Fatal(err)
	}
	status, err := h.ask(ctx, ExitRequest{Command: "status"})
	if status == "wrong native home" {
		t.Fatal(status)
	}
	if err != nil || status != `{"nativeToken":true}` {
		t.Fatalf("native token did not reach child: %v", err)
	}
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(string(code), "vandra-exit:"))
	if err != nil {
		t.Fatal(err)
	}
	offer := &apppb.AddExit{}
	if err := proto.Unmarshal(b, offer); err != nil {
		t.Fatal(err)
	}
	o := offer.Offer
	if len(o.Relays) != 0 {
		t.Fatalf("offer has relays the Node does not: %v", o.Relays)
	}
	// The borrower sees the lending Node, not the lender's label for them.
	if o.Name != "Synthetic Node" {
		t.Fatalf("offer name: %q", o.Name)
	}
	// Compare against the Node's persisted identity, without lending its transport.
	childID, err := loadIdentityFor(child, nodekit.Self{Name: "Exit"})
	if err != nil {
		t.Fatal(err)
	}
	if keywire.NetworkID(o.Network) != childID.Network || keywire.Key(o.HostKey) != childID.Keypair.Public {
		t.Fatal("offer does not identify child")
	}
	if parent.Network == childID.Network || parent.Keypair.Public == childID.Keypair.Public {
		t.Fatal("Exit reused Node identity")
	}
	kp, _ := keywire.GenerateKeypair()
	url := "ws" + strings.TrimPrefix(o.Endpoints[0], "http") + "ws"
	dial := func(token []byte) *keywire.Conn {
		c, err := keywire.DialAnonymous(ctx, "vandra", url, keywire.NetworkID(o.Network), keywire.Key(o.HostKey), kp, token, app.Domain)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		return c
	}
	invitation := dial(nil)
	token, err := invitation.AcceptInvite(ctx, o.Invite, ed25519.PrivateKey(offer.InvitePrivate), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = invitation.Close()
	cl, err := state.NewClient(dial(token), state.ClientOptions{})
	if err != nil {
		t.Fatal(err)
	}
	head, _ := proto.Marshal(&apppb.EngineOpen{Agent: "synthetic", Provider: providerID})
	ch, err := cl.OpenChannel(ctx, "bridge.turn", head)
	if err != nil {
		t.Fatal(err)
	}
	turn, _ := proto.Marshal(&apppb.BridgeTurn{})
	if err := bridge.WriteChunked(ctx, ch, turn); err != nil {
		t.Fatal(err)
	}
	if _, err := bridge.ReadChunked(ctx, ch, 4096); err != nil {
		t.Fatal(err)
	}
	// The Node's relays changing reaches the child without restarting it:
	// the borrower's connection stays and sees each list.
	for _, urls := range [][]string{{"ws://127.0.0.1:1/a", "ws://127.0.0.1:1/b"}, {"ws://127.0.0.1:1/b"}, nil} {
		if _, err := relays.SetRelays(app.SharedRelays{URLs: urls}); err != nil {
			t.Fatal(err)
		}
		for {
			b, err := cl.Query(ctx, "exit.addresses", nil)
			if err != nil {
				t.Fatalf("a relay change disconnected the borrower: %v", err)
			}
			var got exit.Addresses
			if err := json.Unmarshal(b, &got); err != nil {
				t.Fatal(err)
			}
			if slices.Equal(got.Relays, urls) {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	if err := h.SyncProviders(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(child, "keys", "synthetic-"+providerID)); !os.IsNotExist(err) {
		t.Fatalf("deleted provider key retained: %v", err)
	}
	if next, err := cl.OpenChannel(ctx, "bridge.turn", head); err == nil {
		// Channel refusal can arrive on the first read.
		_ = bridge.WriteChunked(ctx, next, turn)
		if _, err := bridge.ReadChunked(ctx, next, 4096); err == nil {
			t.Fatal("deleted provider answered next turn")
		}
	}
	if err := h.SyncProviders(ctx, providers); err != nil {
		t.Fatal(err)
	}
	if err := h.SetEnabled(ctx, false); err != nil {
		t.Fatal(err)
	}
	if _, err := bridge.ReadChunked(ctx, ch, 4096); err == nil {
		t.Fatal("live turn survived disabling Exit")
	}
	if _, err := h.Offer(ctx, &apppb.CreateExitOffer{}, nil); err == nil {
		t.Fatal("offer accepted while off")
	}
	if _, err := cl.Query(ctx, "bridge.engines", nil); err == nil {
		t.Fatal("disabled host answered")
	}
	if err := h.SetEnabled(ctx, true); err != nil {
		t.Fatal(err)
	}
	grants, err := h.Grants(ctx)
	if err != nil || len(grants) != 1 {
		t.Fatalf("retained grants: %v %v", grants, err)
	}
	if grants[0].ExpiresMs != expiry {
		t.Fatal("child changed the requested grant expiry")
	}
	restored, err := state.NewClient(dial(token), state.ClientOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := restored.Query(ctx, "bridge.engines", nil); err != nil {
		t.Fatalf("restored grant: %v", err)
	}
	if _, err := restored.Query(ctx, "session.list", nil); err == nil {
		t.Fatal("Exit exposed sessions")
	}
}

type fixtureExitProviders struct {
	exit.Providers
	dir string
}

func (p fixtureExitProviders) Resolve(_ context.Context, agent, id string) (*bridge.Provider, error) {
	b, err := os.ReadFile(filepath.Join(p.dir, "providers.json"))
	if err != nil {
		return nil, err
	}
	var entries []app.ExitProvider
	if err := json.Unmarshal(b, &entries); err != nil {
		return nil, err
	}
	for _, e := range entries {
		if e.Agent == agent && e.Provider.ID == id {
			return &e.Provider, nil
		}
	}
	return nil, errors.New("provider removed")
}

// Enabling the hosted Exit from inside a command handler must strip the
// command's write tx from the background runner context so it never writes
// into a live or already-ended tx.
func TestHostedExitRunDoesNotInheritCommandTx(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	a := app.New()
	store, err := state.NewMemStore(state.DefaultMemLimits())
	if err != nil {
		t.Fatal(err)
	}
	srv, err := state.Open(ctx, state.Options{Store: store, Limits: app.Limits(), Collections: a.Collections()})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Register(srv); err != nil {
		t.Fatal(err)
	}
	if err := a.ConfigureExits(ctx, nil); err != nil {
		t.Fatal(err)
	}
	called := make(chan error, 1)
	unblock := make(chan struct{})
	h := &hostedExit{
		dir: t.TempDir(),
		exe: "/nonexistent/vandra-exit",
		providers: func(rctx context.Context) ([]app.ExitProvider, error) {
			<-unblock
			// If rctx carried the ended command tx, ExitProviders would hit
			// the sealed tx instead of opening a fresh State.Update.
			_, err := a.ExitProviders(rctx)
			select {
			case called <- err:
			default:
			}
			return nil, errors.New("stop after check")
		},
	}
	t.Cleanup(func() { _ = h.SetEnabled(context.Background(), false) })
	a.ExitHost = h

	n1, _ := keywire.GenerateKeypair()
	s1 := keywire.NewSigner([32]byte{7})
	network := keywire.GenesisNetwork(s1.Public(), app.Domain)
	kp, _ := keywire.GenerateKeypair()
	roster, err := keywire.OpenRoster(network, keywire.MemoryRosterStore(), time.Now, app.Domain)
	if err != nil {
		t.Fatal(err)
	}
	if err := roster.Grant(s1, keywire.Grant{Kind: keywire.GrantOwnerAdd, Signing: s1.Public(), Noise: n1.Public, Node: keywire.NodeID{1}, Name: "n"}); err != nil {
		t.Fatal(err)
	}
	if err := roster.Grant(s1, keywire.Grant{Kind: keywire.GrantMember, Noise: kp.Public, Name: "dev", Expires: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	net, err := keywire.New(keywire.Config{
		Domain: app.Domain, App: "vandra", Network: network, Keypair: n1, Signer: s1, Roster: roster,
		Limits: keywire.DefaultLimits(), Extensions: []keywire.Extension{srv.Extension()},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = net.Close() }()
	hs := httptest.NewServer(net)
	defer hs.Close()
	if err := roster.Grant(s1, keywire.Grant{Kind: keywire.GrantNode, Noise: n1.Public, Name: "n", Endpoints: []string{"ws" + strings.TrimPrefix(hs.URL, "http")}}); err != nil {
		t.Fatal(err)
	}
	devStore, err := state.NewMemStore(state.DefaultMemLimits())
	if err != nil {
		t.Fatal(err)
	}
	devState, err := state.Open(ctx, state.Options{Store: devStore})
	if err != nil {
		t.Fatal(err)
	}
	dev, err := keywire.New(keywire.Config{
		Domain: app.Domain, App: "vandra", Network: network, Keypair: kp, Roster: roster,
		Limits: keywire.DefaultLimits(), Extensions: []keywire.Extension{devState.Extension()},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dev.Close() }()
	cl, err := state.NewClient(state.ForPeer(dev, n1.Public), state.ClientOptions{RequestTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	for !dev.Connected(n1.Public) {
		if ctx.Err() != nil {
			t.Fatal("device did not connect")
		}
		time.Sleep(time.Millisecond)
	}
	b, _ := proto.Marshal(&apppb.SetExitParticipation{Off: false})
	if _, err := cl.CommandResult(ctx, [16]byte{1}, "exit.setParticipation", b); err != nil {
		t.Fatalf("exit.setParticipation: %v", err)
	}
	close(unblock)
	select {
	case err := <-called:
		if err != nil {
			t.Fatalf("hostedExit.run providers failed after command tx sealed: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("hostedExit.run did not call providers")
	}
}

// Turning Exits off while the hosted child keeps failing and restarting must
// not deadlock when the runner refreshes providers through State.Update.
func TestExitSetParticipationOffDoesNotDeadlockWithFailingChild(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	a := app.New()
	store, err := state.NewMemStore(state.DefaultMemLimits())
	if err != nil {
		t.Fatal(err)
	}
	srv, err := state.Open(ctx, state.Options{Store: store, Limits: app.Limits(), Collections: a.Collections()})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Register(srv); err != nil {
		t.Fatal(err)
	}
	if err := a.ConfigureExits(ctx, nil); err != nil {
		t.Fatal(err)
	}
	restarted := make(chan struct{})
	var calls int
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "keys"), 0700); err != nil {
		t.Fatal(err)
	}
	h := &hostedExit{
		dir:    dir,
		exe:    "/nonexistent/vandra-exit",
		relays: func() []string { return nil },
		providers: func(rctx context.Context) ([]app.ExitProvider, error) {
			calls++
			if calls == 1 {
				return a.ExitProviders(rctx)
			}
			if calls == 2 {
				close(restarted)
				// Wait until SetEnabled(false) cancels rctx and blocks on <-done,
				// then touch State.Update as a concurrent refresh would.
				<-rctx.Done()
				return a.ExitProviders(context.Background())
			}
			return nil, rctx.Err()
		},
	}
	t.Cleanup(func() { _ = h.SetEnabled(context.Background(), false) })
	a.ExitHost = h

	n1, _ := keywire.GenerateKeypair()
	s1 := keywire.NewSigner([32]byte{8})
	network := keywire.GenesisNetwork(s1.Public(), app.Domain)
	kp, _ := keywire.GenerateKeypair()
	roster, err := keywire.OpenRoster(network, keywire.MemoryRosterStore(), time.Now, app.Domain)
	if err != nil {
		t.Fatal(err)
	}
	if err := roster.Grant(s1, keywire.Grant{Kind: keywire.GrantOwnerAdd, Signing: s1.Public(), Noise: n1.Public, Node: keywire.NodeID{1}, Name: "n"}); err != nil {
		t.Fatal(err)
	}
	if err := roster.Grant(s1, keywire.Grant{Kind: keywire.GrantMember, Noise: kp.Public, Name: "dev", Expires: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	net, err := keywire.New(keywire.Config{
		Domain: app.Domain, App: "vandra", Network: network, Keypair: n1, Signer: s1, Roster: roster,
		Limits: keywire.DefaultLimits(), Extensions: []keywire.Extension{srv.Extension()},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = net.Close() }()
	hs := httptest.NewServer(net)
	defer hs.Close()
	if err := roster.Grant(s1, keywire.Grant{Kind: keywire.GrantNode, Noise: n1.Public, Name: "n", Endpoints: []string{"ws" + strings.TrimPrefix(hs.URL, "http")}}); err != nil {
		t.Fatal(err)
	}
	devStore, err := state.NewMemStore(state.DefaultMemLimits())
	if err != nil {
		t.Fatal(err)
	}
	devState, err := state.Open(ctx, state.Options{Store: devStore})
	if err != nil {
		t.Fatal(err)
	}
	dev, err := keywire.New(keywire.Config{
		Domain: app.Domain, App: "vandra", Network: network, Keypair: kp, Roster: roster,
		Limits: keywire.DefaultLimits(), Extensions: []keywire.Extension{devState.Extension()},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dev.Close() }()
	cl, err := state.NewClient(state.ForPeer(dev, n1.Public), state.ClientOptions{RequestTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	for !dev.Connected(n1.Public) {
		if ctx.Err() != nil {
			t.Fatal("device did not connect")
		}
		time.Sleep(time.Millisecond)
	}
	on, _ := proto.Marshal(&apppb.SetExitParticipation{Off: false})
	if _, err := cl.CommandResult(ctx, [16]byte{1}, "exit.setParticipation", on); err != nil {
		t.Fatalf("enable exit: %v", err)
	}
	select {
	case <-restarted:
	case <-ctx.Done():
		t.Fatal("hostedExit did not restart after child failure")
	}
	off, _ := proto.Marshal(&apppb.SetExitParticipation{Off: true})
	if _, err := cl.CommandResult(ctx, [16]byte{2}, "exit.setParticipation", off); err != nil {
		t.Fatalf("disable exit: %v", err)
	}
}

// A Node started with a relative state directory hosts its Exit in that same
// directory, not in one nested below it.
func TestHostedExitUsesARelativeDir(t *testing.T) {
	root, err := os.MkdirTemp("", "host-exit-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	t.Chdir(root)
	dir := filepath.Join("state", "exit")
	if err := os.MkdirAll(filepath.Join(dir, "keys"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeFile(filepath.Join(dir, "providers.json"), []byte("[]")); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	h := &hostedExit{
		dir: dir, exe: exe, relaysMoved: make(chan struct{}, 1),
		relays: func() []string { return nil }, name: func() string { return "Synthetic Node" },
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	defer func() { _ = h.SetEnabled(context.Background(), false) }()
	if err := h.SetEnabled(ctx, true); err != nil {
		t.Fatal(err)
	}
	if _, err := h.ask(ctx, ExitRequest{Command: "status"}); err != nil {
		t.Fatalf("Exit does not answer: %v", err)
	}
	lock, err := lockDir(filepath.Join(root, dir))
	if err == nil {
		_ = lock.Close()
	}
	if !errors.Is(err, ErrDirLocked) {
		t.Fatalf("second lock = %v, want %v", err, ErrDirLocked)
	}
	if _, err := os.Stat(filepath.Join(dir, "state")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Exit made a nested state directory: %v", err)
	}
}
