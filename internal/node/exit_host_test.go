package node

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/nodekit"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/apppb"
	"github.com/Bowl42/vandra/internal/bridge"
	"github.com/Bowl42/vandra/internal/exit"
	"google.golang.org/protobuf/proto"
)

// The supervised test process has no native agents or accounts.
func init() {
	if len(os.Args) < 3 || os.Args[1] != "exit" || os.Args[2] != "--node-hosted" {
		return
	}
	var dir string
	for i, arg := range os.Args {
		if arg == "--dir" {
			dir = os.Args[i+1]
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { _, _ = io.Copy(io.Discard, os.Stdin); cancel() }()
	e := standaloneEngine{entered: make(chan struct{}), ended: make(chan struct{})}
	err := RunExit(ctx, ExitConfig{Dir: dir, Listen: "127.0.0.1:0", Relays: &[]string{}, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Start: func(context.Context) (ExitServices, error) {
		return ExitServices{Server: exit.Server{Engines: e, Providers: e, Catalog: e, Limits: e}, Status: func(context.Context) (string, error) { return `[]`, nil }, Close: func() {}}, nil
	}})
	if err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

func TestHostedExitIsolationAndRestart(t *testing.T) {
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
	exe, _ := os.Executable()
	h := &hostedExit{dir: child, exe: exe, relays: func() []string { return nil }}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	defer func() { _ = h.SetEnabled(context.Background(), false) }()
	if err := h.SetEnabled(ctx, true); err != nil {
		t.Fatal(err)
	}
	expiry := time.Now().Add(time.Hour).UnixMilli()
	code, err := h.Offer(ctx, &apppb.CreateExitOffer{Label: "Lent engines", Entries: []*apppb.ExitEntry{{Agent: "synthetic"}}, ExpiresMs: expiry}, nil)
	if err != nil {
		t.Fatal(err)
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
	if o.Name != "Lent engines" {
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
	head, _ := proto.Marshal(&apppb.EngineOpen{Agent: "synthetic"})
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
	if err := h.SetEnabled(ctx, false); err != nil {
		t.Fatal(err)
	}
	if _, err := bridge.ReadChunked(ctx, ch, 4096); err == nil {
		t.Fatal("live turn survived disabling Exit")
	}
	if _, err := h.Offer(ctx, &apppb.CreateExitOffer{}, nil); err == nil {
		t.Fatal("offer accepted while off")
	}
	if _, err := cl.Query(ctx, "bridges.engines", nil); err == nil {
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
	if _, err := restored.Query(ctx, "bridges.engines", nil); err != nil {
		t.Fatalf("restored grant: %v", err)
	}
	if _, err := restored.Query(ctx, "sessions.list", nil); err == nil {
		t.Fatal("Exit exposed sessions")
	}
}
