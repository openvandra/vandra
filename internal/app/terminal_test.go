package app

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

type nativeTestAgent struct {
	*gate
	program string
}

func (a *nativeTestAgent) TerminalProgram() string { return a.program }

func TestNativeTerminalDeviceStanding(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("native terminal requires a Unix Node")
	}
	dir, err := os.MkdirTemp("", "vt-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	devices := newFakeDevices()
	member, temporary := peerOf(1, keywire.RoleMember), peerOf(2, keywire.RoleMember)
	devices.standings[member.Key.String()] = "member"
	devices.standings[temporary.Key.String()] = "temporary"
	bin := t.TempDir()
	program := filepath.Join(t.TempDir(), "agent")
	if err := os.WriteFile(program, []byte("#!/usr/bin/env vandra-test-runtime\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "vandra-test-runtime"), []byte("#!/bin/sh\necho runtime-ready\nexec /bin/cat\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	f := newFixtureWith(t, func(g *gate) Agent { return &nativeTestAgent{g, program} }, func(a *App) {
		a.Devices, a.TerminalHolds, a.Scratch = devices, dir, t.TempDir()
		a.gens.currentOf("gate").searchPath = []string{bin}
	})
	request, err := proto.Marshal(&apppb.TerminalOpen{Agent: "gate"})
	if err != nil {
		t.Fatal(err)
	}
	for _, peer := range []keywire.Peer{temporary, peerOf(3, keywire.RoleMember), peerOf(1, keywire.RoleGuest), peerOf(1, keywire.RoleOwner), {Role: keywire.RoleMember}} {
		err := f.app.viewTerminal(f.ctx, peer, request, nil)
		var r *state.Rejection
		if !errors.As(err, &r) || r.Code != "forbidden" {
			t.Fatalf("peer %v: %v", peer.Role, err)
		}
	}
	ch := newPipeChannel()
	ctx, cancel := context.WithCancel(f.ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- f.app.viewTerminal(ctx, member, request, ch) }()
	read := func() *apppb.TerminalScreen {
		t.Helper()
		select {
		case b := <-ch.toClient:
			var screen apppb.TerminalScreen
			if err := proto.Unmarshal(b, &screen); err != nil {
				t.Fatal(err)
			}
			return &screen
		case err := <-done:
			t.Fatalf("terminal ended: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		return nil
	}
	first := read()
	if !first.Running {
		t.Fatal("permanent device did not attach")
	}
	output := bytes.NewBuffer(first.Data)
	for !bytes.Contains(output.Bytes(), []byte("runtime-ready")) {
		output.Write(read().Data)
	}
	var r *state.Rejection
	if err := f.app.viewTerminal(ctx, member, request, newPipeChannel()); !errors.As(err, &r) || r.Code != "busy" {
		t.Fatalf("second writer: %v", err)
	}
	b, err := proto.Marshal(&apppb.TerminalInput{Action: &apppb.TerminalInput_Data{Data: []byte("device-marker\n")}})
	if err != nil {
		t.Fatal(err)
	}
	ch.toServer <- b
	for !bytes.Contains(read().Data, []byte("device-marker")) {
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
