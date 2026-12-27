package node

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/exit"
	"google.golang.org/protobuf/proto"
)

func TestExitPortReplacementKeepsGrantAndWarnsDirectCallers(t *testing.T) {
	dir, err := os.MkdirTemp("", "exit-port-")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	start := func() func() {
		runCtx, stop := context.WithCancel(ctx)
		done := make(chan error, 1)
		e := standaloneEngine{}
		go func() {
			done <- RunExit(runCtx, ExitConfig{Dir: dir, Listen: "127.0.0.1:0", Relays: &[]string{}, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Start: func(context.Context, string) (ExitServices, error) {
				return ExitServices{Server: exit.Server{Engines: e, Providers: e, Catalog: e, Limits: e}, Status: func(context.Context) (string, error) { return `[]`, nil }, Close: func() {}}, nil
			}})
		}()
		for {
			if _, err := AskExit(dir, `{"Command":"status"}`); err == nil {
				break
			}
			select {
			case err := <-done:
				stop()
				t.Fatalf("host stopped: %v", err)
			case <-ctx.Done():
				stop()
				t.Fatal(ctx.Err())
			case <-time.After(10 * time.Millisecond):
			}
		}
		return func() {
			stop()
			if err := <-done; err != nil {
				t.Error(err)
			}
		}
	}
	stop := start()
	code, err := AskExit(dir, `{"Command":"offer","Label":"synthetic","Entries":[{"agent":"synthetic"}],"Days":1}`)
	if err != nil {
		stop()
		t.Fatal(err)
	}
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(code, "vandra-exit:"))
	if err != nil {
		stop()
		t.Fatal(err)
	}
	offer := &apppb.AddExit{}
	if err := proto.Unmarshal(b, offer); err != nil {
		stop()
		t.Fatal(err)
	}
	kp, _ := keywire.GenerateKeypair()
	address := strings.Replace(offer.Offer.Endpoints[0], "http", "ws", 1) + "ws"
	dial := func(address string, token []byte) *keywire.Conn {
		c, err := keywire.DialAnonymous(ctx, "vandra", address, keywire.NetworkID(offer.Offer.Network), keywire.Key(offer.Offer.HostKey), kp, token, app.Domain)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		return c
	}
	invitation := dial(address, nil)
	token, err := invitation.AcceptInvite(ctx, offer.Offer.Invite, ed25519.PrivateKey(offer.InvitePrivate), nil, nil)
	if err != nil {
		stop()
		t.Fatal(err)
	}
	_ = invitation.Close()
	stop()
	saved, err := os.ReadFile(filepath.Join(dir, "listen"))
	if err != nil {
		t.Fatal(err)
	}
	occupied, err := net.Listen("tcp", string(saved))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = occupied.Close() }()
	stop = start()
	defer stop()
	status, err := AskExit(dir, `{"Command":"status"}`)
	if err != nil || !strings.Contains(status, "new offer") {
		t.Fatalf("missing port-change warning: %s %v", status, err)
	}
	fresh, err := os.ReadFile(filepath.Join(dir, "listen"))
	if err != nil || string(fresh) == string(saved) {
		t.Fatal("port not replaced")
	}
	// A refreshed endpoint (or relay discovery) reconnects with the original grant.
	cl, err := state.NewClient(dial("ws://"+string(fresh)+"/ws", token), state.ClientOptions{})
	if err != nil {
		t.Fatal(err)
	}
	b, err = cl.Query(ctx, "exit.addresses", nil)
	if err != nil {
		t.Fatal(err)
	}
	var addresses exit.Addresses
	if json.Unmarshal(b, &addresses) != nil || len(addresses.Endpoints) == 0 || !strings.Contains(addresses.Endpoints[0], string(fresh)) {
		t.Fatal("new port not published to grantee")
	}
	if _, err := cl.Query(ctx, "bridge.engines", nil); err != nil {
		t.Fatal(err)
	}
}
