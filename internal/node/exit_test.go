package node

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/bridge"
	"github.com/openvandra/vandra/internal/exit"
	"google.golang.org/protobuf/proto"
)

type standaloneEngine struct {
	exit.Providers
	entered, ended chan struct{}
}

func (e standaloneEngine) Engine(string) bridge.Engine { return e }
func (e standaloneEngine) Offered() []exit.Offered {
	return []exit.Offered{{ID: "synthetic", Name: "Synthetic"}}
}
func (e standaloneEngine) Available(context.Context, string) (bool, bool)   { return true, true }
func (e standaloneEngine) Models(context.Context) map[string][]*apppb.Model { return nil }
func (e standaloneEngine) Stored(context.Context) []*apppb.Provider         { return nil }
func (e standaloneEngine) BridgeLimits(string, *bridge.Provider) func(context.Context, []*apppb.LimitWindow) error {
	return nil
}
func (e standaloneEngine) Plans(context.Context, []string) []*apppb.ProviderLimits { return nil }
func (e standaloneEngine) Release(context.Context, string, bool) error             { return nil }
func (e standaloneEngine) Serve(ctx context.Context, _ bridge.BridgeCaller, _ *bridge.Provider, _ *apppb.BridgeTurn, send func(*apppb.BridgeEvent) error) error {
	select {
	case <-e.entered:
		return errors.New("the synthetic engine serves one run")
	default:
	}
	if err := send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Usage{Usage: &apppb.BridgeUsage{Input: 7, Output: 3}}}); err != nil {
		return err
	}
	close(e.entered)
	<-ctx.Done()
	close(e.ended)
	return ctx.Err()
}

// standaloneExit is an Exit run in this process, with a caller granted
// its synthetic engine.
type standaloneExit struct {
	dir  string
	stop func()
	ask  func(ExitRequest) (string, error)
	dial func(keywire.Keypair, []byte) *keywire.Conn
	cl   *state.Client
}

func runStandaloneExit(t *testing.T, ctx context.Context, e standaloneEngine) *standaloneExit {
	t.Helper()
	// Keep the socket path below the platform's bound.
	dir, err := os.MkdirTemp("", "exit-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	ctx, cancel := context.WithCancel(ctx)
	result := make(chan error, 1)
	go func() {
		result <- RunExit(ctx, ExitConfig{Dir: dir, Listen: "127.0.0.1:0", Relays: &[]string{}, Start: func(context.Context, string) (ExitServices, error) {
			return ExitServices{Server: exit.Server{Engines: e, Providers: e, Catalog: e, Limits: e}, Status: func(context.Context) (string, error) { return `[]`, nil }, Close: func() {}}, nil
		}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	}()
	ask := func(q ExitRequest) (string, error) { b, _ := json.Marshal(q); return Ask(dir, string(b)) }
	var code string
	for ctx.Err() == nil {
		code, err = ask(ExitRequest{Command: "offer", Label: "synthetic caller", Entries: []*apppb.ExitEntry{{Agent: "synthetic"}}, Days: 1})
		if err == nil {
			break
		}
		select {
		case err := <-result:
			t.Fatalf("Exit stopped: %v", err)
		case <-time.After(10 * time.Millisecond):
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	stop := sync.OnceFunc(func() {
		cancel()
		if err := <-result; err != nil {
			t.Error(err)
		}
	})
	t.Cleanup(stop)
	dial, cl := connectExitOffer(t, ctx, code)
	return &standaloneExit{dir: dir, stop: stop, ask: ask, dial: dial, cl: cl}
}

func connectExitOffer(t *testing.T, ctx context.Context, code string) (func(keywire.Keypair, []byte) *keywire.Conn, *state.Client) {
	t.Helper()
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(code, "vandra-exit:"))
	if err != nil {
		t.Fatal(err)
	}
	offer := &apppb.AddExit{}
	if err = proto.Unmarshal(b, offer); err != nil {
		t.Fatal(err)
	}
	host := offer.Offer
	url := "ws" + strings.TrimPrefix(host.Endpoints[0], "http") + "ws"
	dial := func(key keywire.Keypair, token []byte) *keywire.Conn {
		c, err := keywire.DialAnonymous(ctx, "vandra", url, keywire.NetworkID(host.Network), keywire.Key(host.HostKey), key, token, app.Domain)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		return c
	}
	kp, _ := keywire.GenerateKeypair()
	invitation := dial(kp, nil)
	token, err := invitation.AcceptInvite(ctx, host.Invite, ed25519.PrivateKey(offer.InvitePrivate), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = invitation.Close()
	cl, err := state.NewClient(dial(kp, token), state.ClientOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return dial, cl
}

func TestStandaloneExitShutdownFinishesUsage(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	e := standaloneEngine{entered: make(chan struct{}), ended: make(chan struct{})}
	x := runStandaloneExit(t, ctx, e)
	head, _ := proto.Marshal(&apppb.EngineOpen{Agent: "synthetic"})
	ch, err := x.cl.OpenChannel(ctx, "bridge.turn", head)
	if err != nil {
		t.Fatal(err)
	}
	turn, _ := proto.Marshal(&apppb.BridgeTurn{})
	if err := bridge.WriteChunked(ctx, ch, turn); err != nil {
		t.Fatal(err)
	}
	select {
	case <-e.entered:
	case <-ctx.Done():
		t.Fatal("engine did not report usage")
	}
	// A run can outlive the borrower's connection, but not its Exit.
	x.stop()
	select {
	case <-e.ended:
	default:
		t.Error("Exit returned with an engine still running")
	}
	loaded, err := exit.OpenHost(x.dir)
	if err != nil {
		t.Fatal(err)
	}
	if g := loaded.Grants(); len(g) != 1 || g[0].Turns != 1 || g[0].InputTokens != 7 || g[0].OutputTokens != 3 {
		t.Error("Exit returned before persisting the turn's usage")
	}
}

func TestStandaloneExitPersistsOnlyAuthorityAndCancelsRevokedTurn(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	e := standaloneEngine{entered: make(chan struct{}), ended: make(chan struct{})}
	x := runStandaloneExit(t, ctx, e)
	dir, ask, dial, cl := x.dir, x.ask, x.dial, x.cl
	if _, err := ask(ExitRequest{Command: "relays", Relays: []string{"ws://127.0.0.1:1/"}}); err == nil {
		t.Fatal("a standalone Exit took relays from its control socket")
	}
	var err error
	if _, err = cl.Query(ctx, "bridge.engines", nil); err != nil {
		t.Fatal(err)
	}
	if _, err = cl.Query(ctx, "session.list", nil); err == nil {
		t.Fatal("session query allowed")
	}
	other, _ := keywire.GenerateKeypair()
	unknown, err := state.NewClient(dial(other, nil), state.ClientOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = unknown.Query(ctx, "bridge.engines", nil); err == nil {
		t.Fatal("ungranted caller allowed")
	}
	head, _ := proto.Marshal(&apppb.EngineOpen{Agent: "synthetic"})
	ch, err := cl.OpenChannel(ctx, "bridge.turn", head)
	if err != nil {
		t.Fatal(err)
	}
	turn, _ := proto.Marshal(&apppb.BridgeTurn{})
	if err = bridge.WriteChunked(ctx, ch, turn); err != nil {
		t.Fatal(err)
	}
	if _, err = bridge.ReadChunked(ctx, ch, 4096); err != nil {
		t.Fatal(err)
	}
	select {
	case <-e.entered:
	case <-ctx.Done():
		t.Fatal("engine did not enter")
	}
	if _, err = ask(ExitRequest{Command: "revoke", Label: "synthetic caller"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-e.ended:
	case <-ctx.Done():
		t.Fatal("revoked turn was not cancelled")
	}
	if _, err = cl.Query(ctx, "bridge.engines", nil); err == nil {
		t.Fatal("revoked caller allowed")
	}
	for ctx.Err() == nil {
		text, err := ask(ExitRequest{Command: "grants"})
		if err != nil {
			t.Fatal(err)
		}
		var grants []*apppb.ExitGrant
		if err = json.Unmarshal([]byte(text), &grants); err != nil {
			t.Fatal(err)
		}
		if len(grants) == 1 && grants[0].Turns == 1 && grants[0].InputTokens == 7 && grants[0].OutputTokens == 3 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if ctx.Err() != nil {
		t.Fatal("usage was not persisted")
	}
	loaded, err := exit.OpenHost(dir)
	if err != nil {
		t.Fatal(err)
	}
	if g := loaded.Grants()[0]; !g.Revoked || g.Turns != 1 {
		t.Fatalf("persisted grant: %v", g)
	}
	for _, name := range []string{"node.db", "cache.db", "scratch", "sessions", "transcripts"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatalf("unexpected application state %s", name)
		}
	}
}
