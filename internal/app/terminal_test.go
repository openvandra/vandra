package app

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/agentprocess"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

type nativeTestAgent struct {
	*gate
	program string
}

func (a *nativeTestAgent) TerminalTitle(_ context.Context, pid int, _ string) (string, string) {
	id := strconv.Itoa(pid)
	return id, "Session " + id
}

func (a *nativeTestAgent) TerminalProgram() string { return a.program }

func (a *nativeTestAgent) TerminalPromptFlag() string { return "--initial" }

func (a *nativeTestAgent) TerminalResumeFlag() string { return "--resume" }

func TestNativeTerminalDeviceStanding(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("native terminal requires a Unix Node")
	}
	// Its holders, shells and resumes outlast the default fixture life
	// under a full run.
	startsProcesses(t)
	dir, err := os.MkdirTemp("", "vt-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	// Dead Unix listeners must not use up the native terminal capacity.
	for _, suffix := range "abcdefghijklmnopqrstuvwxyz234567" {
		path := filepath.Join(dir, "t-"+strings.Repeat("a", 25)+string(suffix)+".sock")
		listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
		if err != nil {
			t.Fatal(err)
		}
		listener.SetUnlinkOnClose(false)
		if err := listener.Close(); err != nil {
			t.Fatal(err)
		}
	}
	devices := newFakeDevices()
	member, temporary := peerOf(1, keywire.RoleMember), peerOf(2, keywire.RoleMember)
	devices.stand(member.Key.String(), "member")
	devices.stand(temporary.Key.String(), "temporary")
	bin := t.TempDir()
	program := filepath.Join(t.TempDir(), "agent")
	if err := os.WriteFile(filepath.Join(bin, "vandra-test-runtime"), []byte("#!/bin/sh\necho runtime-ready-$(basename \"$PWD\")\nprintf '%s\\n' \"$@\"\nexec /bin/cat\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	f := newFixtureWith(t, func(g *gate) Agent { return &nativeTestAgent{g, program} }, func(a *App) {
		a.Devices, a.TerminalHolds, a.Scratch = devices, dir, t.TempDir()
		a.gens.currentOf("gate").searchPath = []string{bin}
	})
	project := filepath.Join(t.TempDir(), "orchard")
	if err := os.Mkdir(project, 0700); err != nil {
		t.Fatal(err)
	}
	create := &apppb.CreateSession{Agent: "gate", Id: sidA, Cwd: project, NativeTerminal: true}
	f.reject("forbidden", "session.create", create)
	f.reject("invalid", "session.create", &apppb.CreateSession{Agent: "gate", Id: sidA, Cwd: project})
	createAs := func(peer keywire.Peer) error {
		return f.doAs(peer, "session.create", create)
	}
	if err := createAs(temporary); err == nil {
		t.Fatal("temporary device created a native session")
	}
	create.Model = "custom"
	if err := createAs(member); err == nil {
		t.Fatal("native session accepted a model override")
	}
	create.Model = ""
	create.TerminalPrompt = "first synthetic prompt"
	if err := createAs(member); err != nil {
		t.Fatal(err)
	}
	f.reject("invalid", "session.send", &apppb.SendMessage{SessionId: sidA, Text: "hello"})
	request, err := proto.Marshal(&apppb.TerminalOpen{Session: sidA, Native: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, peer := range []keywire.Peer{temporary, peerOf(3, keywire.RoleMember), peerOf(1, keywire.RoleGuest), peerOf(1, keywire.RoleOwner), {Role: keywire.RoleMember}} {
		err := asKeywire(f.app, peer, state.KindOpenChannel, "terminal.view", func() error { return f.app.viewTerminal(f.ctx, peer, request, nil) })
		var r *state.Rejection
		if !errors.As(err, &r) || r.Code != "forbidden" {
			t.Fatalf("peer %v: %v", peer.Role, err)
		}
	}
	ch := newPipeChannel()
	ctx, cancel := context.WithTimeout(f.ctx, 10*time.Second)
	defer cancel()
	if err := f.app.viewTerminal(ctx, member, request, newPipeChannel()); !errors.Is(err, agentprocess.ErrNotStarted) {
		t.Fatalf("opening a terminal with no executable: %v", err)
	}
	if err := os.WriteFile(program, []byte("#!/usr/bin/env vandra-test-runtime\n"), 0o700); err != nil {
		t.Fatal(err)
	}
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
	for !bytes.Contains(output.Bytes(), []byte("--initial=first synthetic prompt")) {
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
	create.Id = sidB
	if err := createAs(member); err != nil {
		t.Fatal(err)
	}
	other, _ := proto.Marshal(&apppb.TerminalOpen{Session: sidB, Native: true})
	otherCh := newPipeChannel()
	otherDone := make(chan error, 1)
	go func() { otherDone <- f.app.viewTerminal(ctx, member, other, otherCh) }()
	var otherScreen bytes.Buffer
	for !bytes.Contains(otherScreen.Bytes(), []byte("runtime-ready-orchard")) {
		select {
		case b := <-otherCh.toClient:
			var screen apppb.TerminalScreen
			if err := proto.Unmarshal(b, &screen); err != nil {
				t.Fatal(err)
			}
			otherScreen.Write(screen.Data)
		case err := <-otherDone:
			t.Fatalf("second session: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	if bytes.Contains(otherScreen.Bytes(), []byte("device-marker")) {
		t.Fatal("second session inherited the first terminal screen")
	}
	for f.session(sidA).Native == "" || f.session(sidB).Native == "" {
		select {
		case <-ctx.Done():
			t.Fatal("native titles were not published")
		case <-time.After(10 * time.Millisecond):
		}
	}
	if f.session(sidA).Title == f.session(sidB).Title {
		t.Fatal("two held processes got the same title")
	}
	f.must("session.update", &apppb.UpdateSession{SessionId: sidA, Title: proto.String("My irrigation notes")})
	update := &terminalTitleWatch{agent: "gate", pid: 1}
	f.app.terminalTitles.Store(sidA, update)
	f.app.refreshTerminalTitle(ctx, sidA, update)
	if got := f.session(sidA).Title; got != "My irrigation notes" {
		t.Fatal(got)
	}
	f.must("session.archive", &apppb.ArchiveSession{SessionId: sidB})
	select {
	case err := <-otherDone:
		if errors.Is(err, context.DeadlineExceeded) {
			t.Fatal("archived terminal stayed open until timeout")
		}
	case <-ctx.Done():
		t.Fatal("archive did not stop the other terminal")
	}
	if err := f.app.viewTerminal(ctx, member, other, nil); err == nil {
		t.Fatal("reattached archived session")
	}
	after, err := proto.Marshal(&apppb.TerminalInput{Action: &apppb.TerminalInput_Data{Data: []byte("still-here\n")}})
	if err != nil {
		t.Fatal(err)
	}
	ch.toServer <- after
	for !bytes.Contains(read().Data, []byte("still-here")) {
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}

	native := f.session(sidA).GetNative()
	f.app.stopTerminalSocket("t-" + sidA + ".sock")
	resumeCtx, stopResume := context.WithTimeout(f.ctx, 3*time.Second)
	defer stopResume()
	for {
		_, err := os.Stat(filepath.Join(dir, "t-"+sidA+".sock"))
		if errors.Is(err, os.ErrNotExist) {
			break
		}
		select {
		case <-resumeCtx.Done():
			t.Fatal("the old holder did not retire")
		case <-time.After(10 * time.Millisecond):
		}
	}
	h, _, err := f.app.startAgentTerminal(resumeCtx, sidA)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Release()
	result := make(chan string, 1)
	go func() {
		var output bytes.Buffer
		buf := make([]byte, 1024)
		for output.Len() < 4096 {
			n, err := h.Output().Read(buf)
			output.Write(buf[:n])
			if err != nil || bytes.Contains(output.Bytes(), []byte("--resume="+native)) {
				break
			}
		}
		result <- output.String()
	}()
	select {
	case output := <-result:
		if !strings.Contains(output, "--resume="+native) || strings.Contains(output, "--initial=") {
			t.Fatalf("resuming terminal: %q", output)
		}
	case <-resumeCtx.Done():
		t.Fatal("the new holder did not resume the bound conversation")
	}
}

func TestLegacyTerminalSessionCanBeOpenedToRead(t *testing.T) {
	f := newFixtureWith(t, func(g *gate) Agent { return &nativeTestAgent{gate: g} })
	legacy := &apppb.Session{Id: sidB, Agent: "gate", Native: "legacy", Cwd: t.TempDir(), Title: "Legacy recording", Unlisted: true}
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error { return saveSession(tx, legacy) }); err != nil {
		t.Fatal(err)
	}
	f.must("project.refreshHistory", &apppb.RefreshHistory{})
	f.waitPast("gate:legacy", func(p *apppb.PastSession) bool { return p != nil })
	f.must("session.create", &apppb.CreateSession{Id: sidA, From: "gate:legacy", View: true})
	session := f.session(sidA)
	if !session.GetUnlisted() || session.GetNative() != "legacy" || session.GetNativeTerminal() {
		t.Fatalf("read-only legacy session: %v", session)
	}
	f.reject("invalid", "session.send", &apppb.SendMessage{SessionId: sidA, Text: "must not run"})
	f.reject("invalid", "session.unarchive", &apppb.UnarchiveSession{SessionId: sidA})
}
