package app

import (
	"bytes"
	"context"
	"errors"
	"math/rand/v2"
	"net"
	"strconv"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestTerminalHistoryWrap(t *testing.T) {
	reader, writer := net.Pipe()
	defer func() { _ = reader.Close() }()
	// Non-repeating data catches both a rotated tail and a missing wrap.
	data := make([]byte, 2*terminalHistory+173)
	rng := rand.New(rand.NewPCG(5, 93))
	for i := range data {
		data[i] = byte(rng.Uint32())
	}
	go func() { _, _ = writer.Write(data); _ = writer.Close() }()
	s := shell{stream: reader, changed: make(chan struct{})}
	s.read()
	for _, tc := range []struct {
		at    int
		reset bool
	}{{0, true}, {len(data) - terminalHistory, false}, {len(data) - 127, false}, {len(data), false}} {
		m, end, _ := s.screen(int64(tc.at))
		if m.Restart != tc.reset || end != int64(len(data)) || !bytes.Equal(m.Data, data[max(tc.at, len(data)-terminalHistory):]) {
			t.Fatalf("wrong replay from %d: %d bytes, reset %v", tc.at, len(m.Data), m.Restart)
		}
	}
}

func TestTerminalCapacity(t *testing.T) {
	var ts terminals
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("ZDOTDIR", dir)
	t.Cleanup(ts.shutdown)
	name, err := terminalShell(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var first *shell
	for i := 0; i < 16; i++ {
		s, err := ts.open(terminalKey{sid, strconv.Itoa(i)}, dir, name)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = s
		}
	}
	key := terminalKey{sid, "extra"}
	_, err = ts.open(key, dir, name)
	var rejected *state.Rejection
	if !errors.As(err, &rejected) || rejected.Code != "busy" {
		t.Fatalf("17th shell: %v", err)
	}
	first.stop()
	select {
	case <-first.done:
	case <-time.After(10 * time.Second):
		t.Fatal("slot not released")
	}
	if _, err := ts.open(key, dir, name); err != nil {
		t.Fatal(err)
	}
}

func TestTerminalViewerCapacity(t *testing.T) {
	devices := newFakeDevices()
	member := peerOf(1, keywire.RoleMember)
	devices.stand(member.Key.String(), "member")
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) { a.Devices = devices })
	f.must("session.create", &apppb.CreateSession{Agent: "gate", Id: sid, Cwd: t.TempDir()})
	payload, err := proto.Marshal(&apppb.TerminalOpen{Session: sid})
	if err != nil {
		t.Fatal(err)
	}
	attach := func() func() {
		t.Helper()
		ctx, cancel := context.WithCancel(f.ctx)
		t.Cleanup(cancel)
		ch := newPipeChannel()
		done := make(chan error, 1)
		go func() { done <- f.app.viewTerminal(ctx, member, payload, ch) }()
		select {
		case <-ch.toClient:
		case err := <-done:
			t.Fatalf("attach: %v", err)
		case <-time.After(5 * time.Second):
			t.Fatal("viewer did not attach")
		}
		return func() {
			cancel()
			if err := <-done; !errors.Is(err, context.Canceled) {
				t.Fatalf("disconnect: %v", err)
			}
		}
	}
	var leave []func()
	for range 32 {
		leave = append(leave, attach())
	}
	err = f.app.viewTerminal(f.ctx, member, payload, newPipeChannel())
	var rejected *state.Rejection
	if !errors.As(err, &rejected) || rejected.Code != "busy" {
		t.Fatalf("33rd viewer: %v", err)
	}
	leave[0]()
	leave[0] = attach()
	for _, closeViewer := range leave {
		closeViewer()
	}
}

func TestTerminalBlockedInputCancellation(t *testing.T) {
	s := shell{input: make(chan []byte, 1), done: make(chan struct{})}
	s.input <- []byte("queued")
	frame, err := proto.Marshal(&apppb.TerminalInput{Action: &apppb.TerminalInput_Data{Data: []byte("later")}})
	if err != nil {
		t.Fatal(err)
	}
	ch := &pipeChannel{toServer: make(chan []byte)}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- s.receive(ctx, ch) }()
	ch.toServer <- frame
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("viewer remained blocked on a full input queue")
	}
	if string(<-s.input) != "queued" || len(s.input) != 0 {
		t.Fatal("cancelled input was accepted")
	}
}

func TestTerminalPasteModeAfterHistoryWrap(t *testing.T) {
	const paste = "\x1b[?2004h"
	for _, tc := range []struct {
		dropped, kept, prefix string
	}{
		{paste, "prompt", paste},
		{"old", "shell\x1b[?1049h" + paste, ""},
		{"\x1b[?1049;2004h\x1b[?1049;2004l", "prompt", ""},
		{"\x1b[?1049;2004h\x1bc", "prompt", ""},
	} {
		reader, writer := net.Pipe()
		defer func() { _ = reader.Close() }()
		kept := append([]byte(tc.kept), bytes.Repeat([]byte("a"), terminalHistory-len(tc.kept))...)
		data := append([]byte(tc.dropped), kept...)
		go func() { _, _ = writer.Write(data); _ = writer.Close() }()
		s := shell{stream: reader, changed: make(chan struct{})}
		s.read()
		replay, _, _ := s.screen(-1)
		if !bytes.Equal(replay.Data, append([]byte(tc.prefix), kept...)) {
			t.Fatalf("incorrect mode replay after %q", tc.dropped)
		}
	}
}
