package agentprocess

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// echo is an agent that says back each line it is given, and says why it
// stops when its input ends.
func echo() {
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 4096), maxAtomicInput+1)
	for in.Scan() {
		if in.Text() == "hang" {
			time.Sleep(time.Hour)
		}
		_, _ = os.Stdout.WriteString("echo " + in.Text() + "\n")
	}
	_, _ = os.Stderr.WriteString("input ended\n")
	os.Exit(3)
}

// echoSpec runs echo, held on a socket in a directory short enough for
// one on every platform.
func echoSpec(t *testing.T) Spec {
	t.Helper()
	dir, err := os.MkdirTemp("", "vh")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return Spec{
		Socket: filepath.Join(dir, "s"),
		Name:   exe,
		Args:   []string{"-test.run=^$"},
		Env:    append(os.Environ(), "VANDRA_HOLD_HELPER=echo"),
		Tag:    []byte(`{"model":"m"}`),
	}
}

func holdEcho(t *testing.T, command []string, change ...func(*Spec)) (*Held, Spec) {
	t.Helper()
	spec := echoSpec(t)
	for _, c := range change {
		c(&spec)
	}
	h, err := Hold(context.Background(), command, spec)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		h.Kill()
		h.Forget()
	})
	return h, spec
}

func readLine(t *testing.T, r *bufio.Reader) string {
	t.Helper()
	got := make(chan string, 1)
	go func() {
		line, _ := r.ReadString('\n')
		got <- line
	}()
	select {
	case line := <-got:
		return line
	case <-time.After(10 * time.Second):
		t.Fatal("no output")
		return ""
	}
}

func TestHeldAgentCarriesOnForTheNextNode(t *testing.T) {
	h, spec := holdEcho(t, nil)
	if string(h.Tag) != `{"model":"m"}` || h.Pid == 0 {
		t.Fatalf("tag %s, pid %d", h.Tag, h.Pid)
	}
	out := bufio.NewReader(h.Output())
	if err := h.Write([]byte("before\n")); err != nil {
		t.Fatal(err)
	}
	if got := readLine(t, out); got != "echo before\n" {
		t.Fatalf("got %q", got)
	}
	// A turn starts: what the next Node catches up on starts here.
	if err := h.Mark(); err != nil {
		t.Fatal(err)
	}
	if err := h.SetTag([]byte(`{"model":"n"}`)); err != nil {
		t.Fatal(err)
	}
	if err := h.Write([]byte("one\n")); err != nil {
		t.Fatal(err)
	}
	if got := readLine(t, out); got != "echo one\n" {
		t.Fatalf("got %q", got)
	}
	h.Release()
	// While no Node is there, the agent goes on.
	pid := h.Pid

	again, err := Attach(context.Background(), spec.Socket)
	if err != nil {
		t.Fatal(err)
	}
	if again.Pid != pid || string(again.Tag) != `{"model":"n"}` || string(again.Input) != "one\n" || again.Lost {
		t.Fatalf("pid %d, tag %s, input %q, lost %v", again.Pid, again.Tag, again.Input, again.Lost)
	}
	out = bufio.NewReader(again.Output())
	if got := readLine(t, out); got != "echo one\n" {
		t.Fatalf("caught up on %q", got)
	}
	if err := again.Write([]byte("two\n")); err != nil {
		t.Fatal(err)
	}
	if got := readLine(t, out); got != "echo two\n" {
		t.Fatalf("got %q", got)
	}
	again.CloseInput()
	if rest, _ := io.ReadAll(out); len(rest) != 0 {
		t.Fatalf("more output: %q", rest)
	}
	<-again.Done()
	exit, err := again.Exit()
	if err != nil || !strings.Contains(exit.Status, "3") || !strings.Contains(exit.Stderr, "input ended") {
		t.Fatalf("exit %+v, %v", exit, err)
	}
	again.Forget()
	waitGone(t, spec.Socket)
}

func waitGone(t *testing.T, socket string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	// Not by attaching, which would count as a Node coming.
	for {
		_, err := os.Stat(socket)
		if errors.Is(err, os.ErrNotExist) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("still held: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestANewNodeTakesTheHolderFromTheOld(t *testing.T) {
	old, spec := holdEcho(t, nil)
	h, err := Attach(context.Background(), spec.Socket)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-old.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("the old Node kept the holder")
	}
	if _, err := old.Exit(); err == nil {
		t.Fatal("the old Node was not told it lost the holder")
	}
	out := bufio.NewReader(h.Output())
	if err := h.Write([]byte("x\n")); err != nil {
		t.Fatal(err)
	}
	if got := readLine(t, out); got != "echo x\n" {
		t.Fatalf("got %q", got)
	}
}

func TestAHeldSocketIsNotHeldTwice(t *testing.T) {
	_, spec := holdEcho(t, nil)
	if _, err := Hold(context.Background(), nil, spec); err == nil || !strings.Contains(err.Error(), "already held") {
		t.Fatalf("held twice: %v", err)
	}
}

func TestAnOrphanedHolderEndsItsAgent(t *testing.T) {
	defer func(d time.Duration) { orphanAfter = d }(orphanAfter)
	orphanAfter = 200 * time.Millisecond
	spec := echoSpec(t)
	h, err := Hold(context.Background(), nil, spec)
	if err != nil {
		t.Fatal(err)
	}
	_ = h.Write([]byte("hang\n"))
	h.Release()
	waitGone(t, spec.Socket)
}

func TestTheLogsAreBounded(t *testing.T) {
	h, spec := holdEcho(t, nil, func(s *Spec) { s.MaxOutput = 64 })
	out := bufio.NewReader(h.Output())
	_ = h.Mark()
	line := strings.Repeat("a", 100) + "\n"
	_ = h.Write([]byte(line))
	readLine(t, out)
	h.Release()
	again, err := Attach(context.Background(), spec.Socket)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Release()
	if !again.Lost {
		t.Fatal("an overgrown log was not said lost")
	}
	// What comes after still comes.
	_ = again.Write([]byte("b\n"))
	if got := readLine(t, bufio.NewReader(again.Output())); got != "echo b\n" {
		t.Fatalf("got %q", got)
	}
}

// A log outgrowing its bound starts again from the pinned output, such as
// a request still waiting, and goes on with what follows.
func TestAnOvergrownLogKeepsWhatIsPinned(t *testing.T) {
	h, spec := holdEcho(t, nil, func(s *Spec) { s.MaxOutput = 64 })
	out := bufio.NewReader(h.Output())
	_ = h.Mark()
	_ = h.Pin("r1", []byte("waiting\n"))
	_ = h.Pin("r2", []byte("answered\n"))
	_ = h.Unpin("r2")
	_ = h.Write([]byte(strings.Repeat("a", 100) + "\n"))
	readLine(t, out)
	_ = h.Write([]byte("b\n"))
	readLine(t, out)
	h.Release()
	again, err := Attach(context.Background(), spec.Socket)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Release()
	// The input, within its own bound, is all kept.
	if !again.Lost || string(again.Input) != strings.Repeat("a", 100)+"\nb\n" {
		t.Fatalf("lost %v, input %q", again.Lost, again.Input)
	}
	r := bufio.NewReader(again.Output())
	for _, want := range []string{"waiting\n", "echo b\n"} {
		if got := readLine(t, r); got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	}
}

func TestAHolderOfItsOwnOutlivesItsNode(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := []string{exe, "-test.run=^$"}
	t.Setenv("VANDRA_HOLD_HELPER", "holder")
	h, spec := holdEcho(t, cmd)
	_ = h.Mark()
	_ = h.Write([]byte("kept\n"))
	readLine(t, bufio.NewReader(h.Output()))
	h.Release()
	again, err := Attach(context.Background(), spec.Socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		again.Kill()
		again.Forget()
	})
	if !bytes.Equal(again.Input, []byte("kept\n")) {
		t.Fatalf("input %q", again.Input)
	}
	if got := readLine(t, bufio.NewReader(again.Output())); got != "echo kept\n" {
		t.Fatalf("got %q", got)
	}
}

func TestDetachedHolderDistinguishesDefiniteStartFailure(t *testing.T) {
	spec := echoSpec(t)
	cmd := []string{spec.Name, "-test.run=^$"}
	spec.Name = filepath.Join(filepath.Dir(spec.Socket), "missing")
	t.Setenv("VANDRA_HOLD_HELPER", "holder")
	if _, err := Hold(t.Context(), cmd, spec); !errors.Is(err, ErrNotStarted) {
		t.Fatalf("missing agent: %v", err)
	}
	t.Setenv("VANDRA_COMMAND_HELPER", "1")
	if _, err := Hold(t.Context(), cmd, spec); err == nil || errors.Is(err, ErrNotStarted) {
		t.Fatalf("unexpected holder output: %v", err)
	}
}

func TestAWedgedAgentIsKilled(t *testing.T) {
	spec := echoSpec(t)
	spec.WriteTimeout = 100 * time.Millisecond
	h, err := Hold(context.Background(), nil, spec)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Forget()
	go func() { _, _ = io.Copy(io.Discard, h.Output()) }()
	_ = h.Write([]byte("hang\n"))
	// More than a pipe holds, which the agent never takes.
	for range 4 {
		_ = h.Write(bytes.Repeat([]byte("x"), maxChunk))
	}
	select {
	case <-h.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("the wedged agent was left")
	}
	if exit, _ := h.Exit(); !strings.Contains(exit.Status, "writing its input") {
		t.Fatalf("exit %+v", exit)
	}
}

func TestTheNextNodeSeesTheTagSetJustBeforeLettingGo(t *testing.T) {
	for range 20 {
		h, spec := holdEcho(t, nil)
		want := `{"model":"next"}`
		if err := h.SetTag([]byte(want)); err != nil {
			t.Fatal(err)
		}
		h.Release()
		next, err := Attach(context.Background(), spec.Socket)
		if err != nil {
			t.Fatal(err)
		}
		if string(next.Tag) != want {
			t.Fatalf("tag %s, want %s", next.Tag, want)
		}
		next.Kill()
		next.Forget()
	}
}

// A Node that lets go while the holder still sends it what it missed
// leaves its tag all the same.
func TestATagOutlivesItsNodeHangingUpOnTheOutput(t *testing.T) {
	h, spec := holdEcho(t, nil)
	// More output kept than the holder sends a Node at once.
	line := strings.Repeat("a", 1000) + "\n"
	for range 8 {
		_ = h.Write([]byte(strings.Repeat(line, 1000)))
	}
	_ = h.Write([]byte("end\n"))
	out := bufio.NewReader(h.Output())
	for {
		l, err := out.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if l == "echo end\n" {
			break
		}
	}
	h.Release()
	for i := range 5 {
		brief, err := Attach(context.Background(), spec.Socket)
		if err != nil {
			t.Fatal(err)
		}
		want := fmt.Sprintf(`{"model":"%d"}`, i)
		if err := brief.SetTag([]byte(want)); err != nil {
			t.Fatal(err)
		}
		brief.Release()
		next, err := Attach(context.Background(), spec.Socket)
		if err != nil {
			t.Fatal(err)
		}
		next.Release()
		if string(next.Tag) != want {
			t.Fatalf("tag %s, want %s", next.Tag, want)
		}
	}
}

// A Node busy for a while, taking none of the output, still hears the
// agent out: its holder, which lets go of a Node that stops reading, is
// never kept waiting.
func TestANodeBusyForAWhileKeepsItsHolder(t *testing.T) {
	h, _ := holdEcho(t, nil)
	line := strings.Repeat("a", 200) + "\n"
	_ = h.Write([]byte(strings.Repeat(line, 10000)))
	h.CloseInput()
	select {
	case <-h.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the agent's exit did not come through")
	}
	if _, err := h.Exit(); err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(h.Output())
	if n := bytes.Count(b, []byte("echo a")); n != 10000 {
		t.Fatalf("%d lines came through", n)
	}
}

func TestIncompleteInputDoesNotReachTheAgentAfterReattachment(t *testing.T) {
	h, spec := holdEcho(t, nil)
	// One complete continuation frame followed by a truncated final frame:
	// the same wire prefix left by a write deadline on a large command.
	if err := writeFrame(h.conn, frameWritePart, bytes.Repeat([]byte("x"), maxChunk)); err != nil {
		t.Fatal(err)
	}
	if _, err := h.conn.Write([]byte{frameWrite, 0, 0, 0, 32}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.conn.Write([]byte("partial")); err != nil {
		t.Fatal(err)
	}
	h.Release()
	again, err := Attach(context.Background(), spec.Socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { again.Kill(); again.Forget() })
	if len(again.Input) != 0 {
		t.Fatalf("incomplete input was logged: %d bytes", len(again.Input))
	}
	out := bufio.NewReader(again.Output())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := again.WriteContext(ctx, []byte("normal command\n")); err != nil {
		t.Fatal(err)
	}
	if got := readLine(t, out); got != "echo normal command\n" {
		t.Fatalf("reattached input was misframed: %d bytes", len(got))
	}
	// A complete multi-frame command still arrives as one intact input.
	large := strings.Repeat("y", maxChunk+32) + "\n"
	if err := again.WriteContext(ctx, []byte(large)); err != nil {
		t.Fatal(err)
	}
	if got := readLine(t, out); got != "echo "+large {
		t.Fatalf("complete input was not preserved: %d bytes", len(got))
	}
}

func TestAtomicInputRejectsAnOversizedMessageBeforeWriting(t *testing.T) {
	var out bytes.Buffer
	if err := writeInput(&out, make([]byte, maxAtomicInput+1)); err == nil {
		t.Fatal("oversized input accepted")
	}
	if out.Len() != 0 {
		t.Fatal("oversized input sent a prefix")
	}
}

func TestDiscardAgentStderr(t *testing.T) {
	h, _ := holdEcho(t, nil, func(s *Spec) { s.DiscardStderr = true })
	h.CloseInput()
	_, _ = io.Copy(io.Discard, h.Output())
	<-h.Done()
	exit, err := h.Exit()
	h.Forget()
	if err != nil || exit.Stderr != "" {
		t.Fatal("engine stderr retained")
	}
}

func TestInspectDoesNotDisruptActiveNodeAndFailsClosedWithoutInspectSocket(t *testing.T) {
	h, spec := holdEcho(t, nil, func(s *Spec) {
		s.InspectSocket = filepath.Join(filepath.Dir(s.Socket), "q")
	})
	wantTag := `{"account":"acct-a","open":{"s1":{}}}`
	if err := h.SetTag([]byte(wantTag)); err != nil {
		t.Fatal(err)
	}
	out := bufio.NewReader(h.Output())
	if err := h.Write([]byte("before-inspect\n")); err != nil {
		t.Fatal(err)
	}
	if got := readLine(t, out); got != "echo before-inspect\n" {
		t.Fatalf("before inspect: %q", got)
	}

	// Repeated read-only Inspect calls must report state without dropping h.
	for range 3 {
		info, err := Inspect(context.Background(), spec.Socket, spec.InspectSocket)
		if err != nil {
			t.Fatalf("Inspect: %v", err)
		}
		if !info.Attached || info.Exited || string(info.Tag) != wantTag || info.Pid != h.Pid {
			t.Fatalf("Inspect = %+v, want attached=true exited=false pid=%d tag=%s", info, h.Pid, wantTag)
		}
	}

	// Active connection must still stream uninterrupted with zero EOF.
	if err := h.Write([]byte("after-inspect\n")); err != nil {
		t.Fatalf("Write after Inspect: %v", err)
	}
	if got := readLine(t, out); got != "echo after-inspect\n" {
		t.Fatalf("after inspect: %q", got)
	}

	// Releasing h must make Attached false while preserving tag.
	h.Release()
	deadline := time.Now().Add(2 * time.Second)
	for {
		info, err := Inspect(context.Background(), spec.Socket, spec.InspectSocket)
		if err != nil {
			t.Fatalf("Inspect after release: %v", err)
		}
		if !info.Attached {
			if string(info.Tag) != wantTag {
				t.Fatalf("tag after release = %s, want %s", info.Tag, wantTag)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Inspect still saw Attached=true after Release")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Clean up holder.
	reattached, err := Attach(context.Background(), spec.Socket)
	if err != nil {
		t.Fatal(err)
	}
	reattached.Kill()
	reattached.Forget()

	// Opt-out holder (empty InspectSocket, default for non-agy holders) must
	// not bind any extra socket in the socket directory.
	plain, plainSpec := holdEcho(t, nil)
	entries, err := os.ReadDir(filepath.Dir(plainSpec.Socket))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != filepath.Base(plainSpec.Socket) {
		t.Fatalf("non-inspectable holder created unexpected files: %v", entries)
	}
	plain.Kill()
	plain.Forget()

	// Unbindable InspectSocket must NOT prevent the holder from starting and
	// serving the agent; Inspect simply fails closed.
	badInspect := filepath.Join(t.TempDir(), "no-such-dir", "q")
	degraded, degradedSpec := holdEcho(t, nil, func(s *Spec) {
		s.InspectSocket = badInspect
	})
	degradedOut := bufio.NewReader(degraded.Output())
	if err := degraded.Write([]byte("still-alive\n")); err != nil {
		t.Fatalf("Write on degraded holder: %v", err)
	}
	if got := readLine(t, degradedOut); got != "echo still-alive\n" {
		t.Fatalf("degraded holder output = %q", got)
	}
	if _, err := Inspect(context.Background(), degradedSpec.Socket, badInspect); err == nil || errors.Is(err, ErrNotHeld) {
		t.Fatalf("Inspect with unbindable inspect socket = %v, want non-ErrNotHeld error", err)
	}
	degraded.Kill()
	degraded.Forget()
}

func TestInspectPipeRoundTripAndLegacyFailClosed(t *testing.T) {
	dir := t.TempDir()
	sock := filepath.Join(dir, "0123456789abcdef")
	qsock := filepath.Join(dir, "q0123456789abcde")
	if len(qsock) > len(sock) {
		t.Fatalf("inspect socket longer than main socket: %d > %d", len(qsock), len(sock))
	}

	// 1. Missing socket -> ErrNotHeld.
	if _, err := Inspect(context.Background(), sock, qsock); !errors.Is(err, ErrNotHeld) {
		t.Fatalf("missing socket = %v, want ErrNotHeld", err)
	}

	// 2. Existing socket with empty inspectSock or missing inspect socket -> fail closed (non-ErrNotHeld).
	if err := os.WriteFile(sock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Inspect(context.Background(), sock, ""); err == nil || errors.Is(err, ErrNotHeld) {
		t.Fatalf("empty inspectSock = %v, want fail-closed error", err)
	}
	if _, err := Inspect(context.Background(), sock, qsock); err == nil || errors.Is(err, ErrNotHeld) {
		t.Fatalf("missing inspect socket = %v, want fail-closed error", err)
	}

	// 3. Full serveInspect <-> Inspect wire round-trip over net.Pipe without
	//    disrupting h.node / h.conn.
	dummyNode, dummyPeer := net.Pipe()
	defer func() {
		_ = dummyNode.Close()
		_ = dummyPeer.Close()
	}()
	h := &holder{
		pid:  4242,
		node: dummyNode,
		conn: dummyNode,
		tag:  json.RawMessage(`{"account":"acct-a","open":{"s1":{}}}`),
		in:   []byte("prompt-line\n"),
	}
	origDial := dialSocket
	dialSocket = func(_ context.Context, got string) (net.Conn, error) {
		if got != qsock {
			return nil, fmt.Errorf("dialed %q, want %q", got, qsock)
		}
		client, server := net.Pipe()
		go h.serveInspect(server)
		return client, nil
	}
	t.Cleanup(func() { dialSocket = origDial })

	info, err := Inspect(context.Background(), sock, qsock)
	if err != nil {
		t.Fatalf("Inspect over pipe: %v", err)
	}
	if !info.Attached || info.Exited || info.Pid != 4242 || string(info.Tag) != string(h.tag) || string(info.InputLog) != string(h.in) {
		t.Fatalf("Inspect info = %+v, want pid=4242 attached=true tag=%s input=%q", info, h.tag, h.in)
	}
	if h.node != dummyNode || h.conn != dummyNode {
		t.Fatal("serveInspect disturbed h.node/h.conn")
	}
}
