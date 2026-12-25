package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestSessionTerminal(t *testing.T) {
	start := time.Now()
	shellStarted, firstOutput, markerSeen := "not observed", "not observed", "not observed"
	defer func() {
		if t.Failed() {
			t.Logf("elapsed since test start: shell running=%s, first output=%s, marker=%s", shellStarted, firstOutput, markerSeen)
		}
	}()

	devices := newFakeDevices()
	member := peerOf(1, keywire.RoleMember)
	temporary := peerOf(2, keywire.RoleMember)
	devices.stand(member.Key.String(), "member")
	devices.stand(temporary.Key.String(), "temporary")
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) { a.Devices = devices })
	dir := t.TempDir()
	if runtime.GOOS != "windows" {
		home := t.TempDir()
		// Keep zsh's first-run wizard from reading the test's commands.
		for _, name := range []string{".zshenv", ".zshrc"} {
			if err := os.WriteFile(filepath.Join(home, name), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		t.Setenv("HOME", home)
		t.Setenv("ZDOTDIR", home)
		t.Setenv("ENV", "")
		t.Setenv("BASH_ENV", "")
		t.Setenv("PROMPT_COMMAND", "")
		t.Setenv("PS1", "$ ")
	}
	f.must("session.create", &apppb.CreateSession{Agent: "gate", Id: sid, Cwd: dir})
	payload := func(session, id string, start bool) []byte {
		b, err := proto.Marshal(&apppb.TerminalOpen{Session: session, Terminal: id, Start: start})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}

	for _, tc := range []struct {
		peer     keywire.Peer
		id, code string
	}{
		{keywire.Peer{Role: keywire.RoleGuest}, sid, "forbidden"},
		{keywire.Peer{Role: keywire.RoleOwner}, sid, "forbidden"},
		{temporary, sid, "forbidden"},
		{peerOf(3, keywire.RoleMember), sid, "forbidden"},
		{member, otherSid, "not_found"},
	} {
		err := asKeywire(f.app, tc.peer, state.KindOpenChannel, "terminal.view", func() error {
			return f.app.viewTerminal(f.ctx, tc.peer, payload(tc.id, sid, true), newPipeChannel())
		})
		var r *state.Rejection
		if !errors.As(err, &r) || r.Code != tc.code {
			t.Fatalf("expected %s, got %v", tc.code, err)
		}
	}
	attach := func(session, terminal string, start bool) (*pipeChannel, context.CancelFunc, <-chan error) {
		ctx, cancel := context.WithCancel(f.ctx)
		t.Cleanup(cancel)
		ch := newPipeChannel()
		done := make(chan error, 1)
		args := payload(session, terminal, start)
		go func() { done <- f.app.viewTerminal(ctx, member, args, ch) }()
		return ch, cancel, done
	}
	disconnect := func(cancel context.CancelFunc, done <-chan error) {
		t.Helper()
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("detaching a viewer returned %v", err)
		}
	}
	next := func(ch *pipeChannel) *apppb.TerminalScreen {
		t.Helper()
		select {
		case b := <-ch.toClient:
			var m apppb.TerminalScreen
			if err := proto.Unmarshal(b, &m); err != nil {
				t.Fatal(err)
			}
			return &m
		case <-f.ctx.Done():
			t.Fatal("no terminal state")
			return nil
		}
	}
	ch, detach, done := attach(sid, "", false)
	if next(ch).Running {
		t.Fatal("attach started a shell")
	}
	disconnect(detach, done)
	ch, detach, done = attach(sid, sid, true)
	screen := next(ch)
	if !screen.Running || screen.Shell == "" {
		t.Fatalf("expected a running shell with its name: %v", screen)
	}
	shellStarted = time.Since(start).String()
	// The first screen can report a running PTY before the shell writes its prompt.
	for len(screen.Data) == 0 {
		screen = next(ch)
		if !screen.Running {
			t.Fatal("shell exited before its first output")
		}
	}
	firstOutput = time.Since(start).String()
	send := func(in *apppb.TerminalInput) {
		b, err := proto.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		ch.toServer <- b
	}
	command := "echo first > marker\r"
	if runtime.GOOS != "windows" {
		// Only the shell's output, not the PTY echo, contains the joined word.
		send(&apppb.TerminalInput{Action: &apppb.TerminalInput_Data{Data: []byte("echo shell-''ready\r")}})
		var output string
		for !strings.Contains(output, "shell-ready") {
			output += string(next(ch).Data)
			if len(output) > 64<<10 {
				t.Fatal("shell did not answer the readiness probe")
			}
		}
		command = "echo \"$SHELL\" > marker\r"
	}
	send(&apppb.TerminalInput{Action: &apppb.TerminalInput_Data{Data: []byte(command)}})
	// The file proves the command ran in this conversation's working directory.
	for {
		if b, err := os.ReadFile(filepath.Join(dir, "marker")); err == nil && len(b) > 0 {
			markerSeen = time.Since(start).String()
			if got := filepath.Base(strings.TrimSpace(string(b))); runtime.GOOS != "windows" && got != screen.Shell {
				t.Fatalf("shell environment names %q, terminal reports %q", got, screen.Shell)
			}
			break
		}
		select {
		case <-f.ctx.Done():
			t.Fatal("no marker")
		case <-time.After(10 * time.Millisecond):
		}
	}
	disconnect(detach, done)
	f.must("session.create", &apppb.CreateSession{Agent: "gate", Id: otherSid, Cwd: dir})
	other, leave, otherDone := attach(otherSid, sid, false)
	if m := next(other); m.Running || len(m.GetTerminals().GetItems()) != 0 {
		t.Fatal("another session in the same directory saw the shell")
	}
	disconnect(leave, otherDone)
	second, leaveSecond, secondDone := attach(sid, otherSid, true)
	secondScreen := next(second)
	if !secondScreen.Running || secondScreen.Terminal != otherSid || len(secondScreen.GetTerminals().GetItems()) != 2 {
		t.Fatalf("expected two independent terminals: %v", secondScreen)
	}
	ch, _, done = attach(sid, sid, true)
	m := next(ch)
	if !m.Running || !strings.Contains(string(m.Data), "marker") {
		t.Fatalf("did not reattach with history: %v", m)
	}
	send(&apppb.TerminalInput{Action: &apppb.TerminalInput_Data{Data: make([]byte, (16<<10)+1)}})
	if err := <-done; err == nil {
		t.Fatal("accepted oversized terminal input")
	}
	ch, _, done = attach(sid, sid, false)
	_ = next(ch)
	send(&apppb.TerminalInput{Action: &apppb.TerminalInput_Size{Size: &apppb.TerminalSize{Cols: 1001, Rows: 30}}})
	if err := <-done; err == nil {
		t.Fatal("accepted oversized terminal")
	}
	ch, detach, done = attach(sid, "", false)
	if list := next(ch); list.Running || len(list.Data) != 0 || len(list.GetTerminals().GetItems()) != 2 {
		t.Fatalf("expected only the list of running terminals: %v", list)
	}
	disconnect(detach, done)
	ch, detach, done = attach(sid, sid, false)
	if !next(ch).Running {
		t.Fatal("abandon stopped shell")
	}
	send(&apppb.TerminalInput{Action: &apppb.TerminalInput_Stop{Stop: true}})
	for next(ch).Running {
	}
	disconnect(detach, done)
	for {
		m := next(second)
		if !m.Running || m.Terminal != otherSid {
			t.Fatal("closing the first shell stopped the second one")
		}
		if list := m.GetTerminals().GetItems(); len(list) == 1 && list[0].Id == otherSid {
			break
		}
	}
	reopened, leaveReopened, reopenedDone := attach(sid, sid, true)
	if !next(reopened).Running {
		t.Fatal("could not start another terminal")
	}
	f.must("session.archive", &apppb.ArchiveSession{SessionId: sid})
	for next(second).Running {
	}
	for next(reopened).Running {
	}
	disconnect(leaveSecond, secondDone)
	disconnect(leaveReopened, reopenedDone)
}
