package main

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/url"
	"os"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/Bowl42/vandra/internal/apppb"
	"github.com/Bowl42/vandra/internal/bridge"
	"github.com/Bowl42/vandra/internal/exit"
	"github.com/Bowl42/vandra/internal/node"
)

// A Node started by a test runs this binary as its shipped plugins and as
// its Exit, a synthetic one.
func init() {
	plugins := map[string]func([]string) error{"admission-plugin": runAdmissionPlugin, "router-plugin": runRouterPlugin}
	if len(os.Args) == 3 && plugins[os.Args[1]] != nil {
		if plugins[os.Args[1]](os.Args[2:]) != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	if len(os.Args) < 5 || os.Args[1] != "exit" || os.Args[2] != "--node-hosted" {
		return
	}
	dir := ""
	for i, arg := range os.Args[:len(os.Args)-1] {
		if arg == "--dir" {
			dir = os.Args[i+1]
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { _, _ = io.Copy(io.Discard, os.Stdin); cancel() }()
	if err := runSyntheticExit(ctx, dir, ""); err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

func runSyntheticExit(ctx context.Context, dir, name string) error {
	e := syntheticLender{}
	return node.RunExit(ctx, node.ExitConfig{Dir: dir, Name: name, Listen: "127.0.0.1:0", Relays: &[]string{}, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Start: func(context.Context) (node.ExitServices, error) {
		return node.ExitServices{Server: exit.Server{Engines: e, Providers: e, Catalog: e, Limits: e}, Status: func(context.Context) (string, error) { return `[]`, nil },
			Policy: func([]exit.LendingPolicy) error { return nil }, Close: func() {}}, nil
	}})
}

type syntheticLender struct{ exit.Providers }

func (e syntheticLender) Engine(string) bridge.Engine { return e }
func (e syntheticLender) Offered() []exit.Offered {
	return []exit.Offered{{ID: "synthetic", Name: "Synthetic"}}
}
func (e syntheticLender) Available(context.Context, string) (bool, bool)   { return true, true }
func (e syntheticLender) Models(context.Context) map[string][]*apppb.Model { return nil }
func (e syntheticLender) Stored(context.Context) []*apppb.Provider         { return nil }
func (e syntheticLender) BridgeLimits(string, *bridge.Provider) func(context.Context, []*apppb.LimitWindow) error {
	return nil
}
func (e syntheticLender) Plans(context.Context, []string) []*apppb.ProviderLimits { return nil }
func (e syntheticLender) Release(context.Context, string, bool) error             { return nil }
func (e syntheticLender) Serve(ctx context.Context, _ bridge.BridgeCaller, _ *bridge.Provider, _ *apppb.BridgeTurn, _ func(*apppb.BridgeEvent) error) error {
	<-ctx.Done()
	return ctx.Err()
}

// socketDir is short enough for a control socket.
func socketDir(t *testing.T) string {
	dir, err := os.MkdirTemp("", "vx")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func waitFor(t *testing.T, ctx context.Context, done <-chan error, ready func() error) {
	t.Helper()
	for ready() != nil {
		select {
		case err := <-done:
			t.Fatalf("stopped: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func TestExitsAddListRemoveThroughTheNode(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))

	lenderDir, lent := socketDir(t), make(chan error, 1)
	go func() { lent <- runSyntheticExit(ctx, lenderDir, "Synthetic Lender") }()
	var code string
	waitFor(t, ctx, lent, func() (err error) {
		code, err = node.AskExit(lenderDir, `{"Command":"offer","Label":"synthetic","Entries":[{"agent":"synthetic"}],"Days":1}`)
		return err
	})
	offer, err := exit.DecodeOffer(code)
	if err != nil {
		t.Fatal(err)
	}
	at, err := url.Parse(offer.Offer.Endpoints[0])
	if err != nil {
		t.Fatal(err)
	}

	dir, running := socketDir(t), make(chan error, 1)
	go func() {
		running <- node.Run(ctx, node.Config{Dir: dir, Listen: "127.0.0.1:0", Relays: &[]string{}, Web: fstest.MapFS{}, Log: quiet})
	}()
	exits := func(stdin, verb string, args ...string) (string, error) {
		var out bytes.Buffer
		args = append([]string{"--dir", dir}, args...)
		if verb != "" {
			args = append([]string{verb}, args...)
		}
		err := runExits(args, strings.NewReader(stdin), &out)
		return out.String(), err
	}
	waitFor(t, ctx, running, func() error { _, err := node.Ask(dir, "exits"); return err })

	for _, bad := range []string{"", "vandra-exit:", "!bad", strings.Repeat("a", exit.MaxOfferCode+1), code[:len(code)-8] + "!", "x" + code} {
		if _, err := exits(bad, "add", "-"); err == nil || err.Error() != "invalid Exit offer" {
			t.Fatalf("malformed offer: %v", err)
		}
	}
	// The lender listens on loopback, reachable only at an address given.
	added, err := exits("  "+code+"\n", "add", "--address", at.Host, "-")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(added, "added Synthetic Lender") || !strings.Contains(added, "synthetic") {
		t.Fatalf("added: %q", added)
	}
	id := strings.Fields(strings.TrimPrefix(added, "added Synthetic Lender"))[0]
	list, err := exits("", "")
	if err != nil || !strings.Contains(list, id) || !strings.Contains(list, "reachable") {
		t.Fatalf("list: %q %v", list, err)
	}
	if _, err := exits("", "remove", "00"); err == nil {
		t.Fatal("removed an Exit no id begins with")
	}
	if out, err := exits("", "remove", id[:6]); err != nil || !strings.HasPrefix(out, "removed Synthetic Lender "+id) {
		t.Fatalf("remove: %q %v", out, err)
	}
	if list, err := exits("", ""); err != nil || list != "" {
		t.Fatalf("after removal: %q %v", list, err)
	}
	cancel()
	for _, done := range []chan error{lent, running} {
		if err := <-done; err != nil && ctx.Err() == nil {
			t.Error(err)
		}
	}
}
