package node

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/openvandra/keywire/go"
)

// A Node asked to pair hands out a fresh invite, and the one before it is
// spent.
func TestPairAsksTheRunningNodeForAFreshInvite(t *testing.T) {
	dir := shortDir(t)
	n := start(t, dir)
	link, err := Ask(dir, "pair")
	if err != nil {
		t.Fatal(err)
	}
	secret := inviteSecret(t, strings.Fields(link)[0])
	kp, _ := keywire.GenerateKeypair()
	if _, err := client(t, n.network, kp).Pair(ctx(t), n.url, n.key, n.secret, keywire.PairRequest{Kind: keywire.PairDevice}, nil); err == nil {
		t.Fatal("the invite printed at startup still pairs")
	}
	conn, err := pairAllowed(t, n, client(t, n.network, kp), secret)
	if err != nil {
		t.Fatalf("fresh invite: %v", err)
	}
	_ = conn.Close()
	if _, err := Ask(dir, "nonsense"); err == nil {
		t.Fatal("an unknown request was answered")
	}
}

func TestOneNodePerDirectory(t *testing.T) {
	dir := shortDir(t)
	start(t, dir)
	err := Run(context.Background(), Config{
		Dir: dir, Listen: "127.0.0.1:0", Web: fstest.MapFS{},
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err == nil || !strings.Contains(err.Error(), "another Node is running") {
		t.Fatalf("second Node: %v", err)
	}
}

func TestControlSocketPathMustFit(t *testing.T) {
	dir := filepath.Join(shortDir(t), strings.Repeat("d", 100))
	if _, err := listenControl(dir); err == nil || !strings.Contains(err.Error(), "too long") {
		t.Fatalf("listen: %v", err)
	}
	if _, err := Ask(shortDir(t), "pair"); err == nil {
		t.Fatal("asked a Node that is not running")
	}
}
