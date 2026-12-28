package agentplugin

import (
	"bytes"
	"context"
	"errors"
	"io"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
)

type fakeTermAgent struct {
	testAgent
	mu      sync.Mutex
	streams []*fakeTermStream
	initial []byte
}

func (a *fakeTermAgent) OpenTerminal(_ context.Context, s app.SessionRef, cols, rows int) (app.TerminalStream, error) {
	st := &fakeTermStream{
		session: s,
		cols:    cols,
		rows:    rows,
		initial: a.initial,
		wrote:   make(chan []byte, 4),
		resized: make(chan [2]int, 4),
		stopped: make(chan struct{}),
		closed:  make(chan struct{}),
	}
	a.mu.Lock()
	a.streams = append(a.streams, st)
	a.mu.Unlock()
	return st, nil
}

type fakeTermStream struct {
	session app.SessionRef
	cols    int
	rows    int
	initial []byte

	wrote   chan []byte
	resized chan [2]int
	stopped chan struct{}
	closed  chan struct{}

	stopOnce  sync.Once
	closeOnce sync.Once
	stopCount atomic.Int32
}

func (s *fakeTermStream) Stream(ctx context.Context, send func(app.TerminalScreen) error) error {
	if err := send(app.TerminalScreen{Data: s.initial, Running: true, Restart: true, Shell: "agy"}); err != nil {
		return err
	}
	for {
		select {
		case data := <-s.wrote:
			if err := send(app.TerminalScreen{Data: append([]byte("echo:"), data...), Running: true, Shell: "agy"}); err != nil {
				return err
			}
		case <-s.stopped:
			return send(app.TerminalScreen{Running: false, Shell: "agy"})
		case <-ctx.Done():
			return context.Cause(ctx)
		}
	}
}

func (s *fakeTermStream) Write(ctx context.Context, data []byte) error {
	cp := append([]byte(nil), data...)
	select {
	case s.wrote <- cp:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *fakeTermStream) Resize(ctx context.Context, cols, rows int) error {
	select {
	case s.resized <- [2]int{cols, rows}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *fakeTermStream) Stop(context.Context) error {
	s.stopCount.Add(1)
	s.stopOnce.Do(func() { close(s.stopped) })
	return nil
}

func (s *fakeTermStream) Close() error {
	s.closeOnce.Do(func() { close(s.closed) })
	return nil
}

func startPipedPlugin(t *testing.T, a app.Agent) *Plugin {
	t.Helper()
	nodeToPluginR, nodeToPluginW := io.Pipe()
	pluginToNodeR, pluginToNodeW := io.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = Serve(func(context.Context, Init) (app.Agent, error) { return a, nil }, nodeToPluginR, pluginToNodeW)
	}()
	p := &Plugin{name: "piped"}
	c := newConn(pluginToNodeR, nodeToPluginW, p.handle)
	c.arrive = p.arrive
	c.abort = func() {
		_ = nodeToPluginW.Close()
		_ = pluginToNodeR.Close()
	}
	go func() { _ = c.run() }()
	var info apppb.PluginInfo
	if err := c.call(t.Context(), "initialize", &apppb.PluginInitialize{Protocol: Protocol, Dir: t.TempDir()}, &info); err != nil {
		t.Fatalf("initialize: %v", err)
	}
	p.c, p.stdin, p.info = c, nodeToPluginW, &info
	t.Cleanup(func() {
		_ = nodeToPluginW.Close()
		_ = pluginToNodeW.Close()
		_ = nodeToPluginR.Close()
		_ = pluginToNodeR.Close()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Error("piped server did not stop")
		}
	})
	return p
}

func TestTerminalStreamRoundTripChunkingDetachAndBounds(t *testing.T) {
	big := bytes.Repeat([]byte("x"), app.MaxTerminalOutput+1024)
	agent := &fakeTermAgent{testAgent: testAgent{dir: t.TempDir()}, initial: big}
	p := startPipedPlugin(t, agent)

	if !p.Declares(reflect.TypeFor[app.TerminalStreamer]()) {
		t.Fatal("expected terminal_stream capability to be declared")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	// 1. Detach on cancel must close stream without calling Stop(), and auto-chunk large screens.
	attachCtx, detach := context.WithCancel(ctx)
	stream, err := p.OpenTerminal(attachCtx, app.SessionRef{ID: "s1", Native: "n1"}, 80, 24)
	if err != nil {
		t.Fatalf("OpenTerminal: %v", err)
	}
	defer func() { _ = stream.Close() }()

	var got bytes.Buffer
	screens := make(chan app.TerminalScreen, 8)
	done := make(chan error, 1)
	go func() {
		done <- stream.Stream(attachCtx, func(sc app.TerminalScreen) error {
			if len(sc.Data) > app.MaxTerminalOutput {
				t.Errorf("chunk size %d exceeds limit %d", len(sc.Data), app.MaxTerminalOutput)
			}
			screens <- sc
			return nil
		})
	}()

	var firstRestart, secondRestart bool
	for i := 0; got.Len() < len(big); i++ {
		sc := <-screens
		switch i {
		case 0:
			firstRestart = sc.Restart
		case 1:
			secondRestart = sc.Restart
		}
		if !sc.Running || sc.Shell != "agy" {
			t.Fatalf("unexpected initial screen: running=%v shell=%q", sc.Running, sc.Shell)
		}
		got.Write(sc.Data)
	}
	if !firstRestart || secondRestart {
		t.Fatalf("restart flags = (%v, %v), want (true, false)", firstRestart, secondRestart)
	}
	if !bytes.Equal(got.Bytes(), big) {
		t.Fatalf("reconstructed %d bytes, want %d", got.Len(), len(big))
	}

	// Reject out-of-bounds input and resize.
	if err := stream.Write(attachCtx, make([]byte, app.MaxTerminalInput+1)); err == nil {
		t.Fatal("oversized Write should fail")
	}
	if err := stream.Resize(attachCtx, 0, 24); err == nil {
		t.Fatal("zero-col Resize should fail")
	}
	if err := stream.Resize(attachCtx, 1001, 24); err == nil {
		t.Fatal("oversized Resize should fail")
	}

	// Working input & resize.
	if err := stream.Resize(attachCtx, 120, 40); err != nil {
		t.Fatalf("Resize: %v", err)
	}
	if err := stream.Write(attachCtx, []byte("hello")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	echo := <-screens
	if string(echo.Data) != "echo:hello" {
		t.Fatalf("echo = %q, want echo:hello", echo.Data)
	}

	agent.mu.Lock()
	first := agent.streams[0]
	agent.mu.Unlock()
	if gotSize := <-first.resized; gotSize != [2]int{120, 40} {
		t.Fatalf("resized = %v, want [120 40]", gotSize)
	}
	if first.session.ID != "s1" || first.session.Native != "n1" || first.cols != 80 || first.rows != 24 {
		t.Fatalf("unexpected open params: session=%+v cols=%d rows=%d", first.session, first.cols, first.rows)
	}

	// Detach via cancel: Close() runs, Stop() does NOT run.
	detach()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("detach err = %v, want context.Canceled", err)
	}
	select {
	case <-first.closed:
	case <-time.After(2 * time.Second):
		t.Fatal("plugin stream not closed on detach")
	}
	if first.stopCount.Load() != 0 {
		t.Fatalf("Stop called %d times on detach, want 0", first.stopCount.Load())
	}

	// 2. Explicit Stop() ends cleanly with running=false.
	stream2, err := p.OpenTerminal(ctx, app.SessionRef{ID: "s1", Native: "n1"}, 90, 30)
	if err != nil {
		t.Fatalf("second OpenTerminal: %v", err)
	}
	defer func() { _ = stream2.Close() }()
	screens2 := make(chan app.TerminalScreen, 8)
	done2 := make(chan error, 1)
	go func() {
		done2 <- stream2.Stream(ctx, func(sc app.TerminalScreen) error {
			screens2 <- sc
			return nil
		})
	}()
	<-screens2
	if err := stream2.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if err := <-done2; err != nil {
		t.Fatalf("stream2 err = %v, want nil", err)
	}
	// Drain until the final running=false frame.
	var sawEnd bool
	for len(screens2) > 0 {
		if sc := <-screens2; !sc.Running {
			sawEnd = true
		}
	}
	if !sawEnd {
		t.Fatal("expected final running=false screen after Stop")
	}
}

func TestTerminalOutputRejectsOversizedFrame(t *testing.T) {
	p := &Plugin{name: "bounds"}
	payload := `{"out":"1","data":"` + string(bytes.Repeat([]byte("A"), ((app.MaxTerminalOutput+16)/3)*4)) + `","running":true}`
	if _, err := p.handle(t.Context(), "output/terminal", []byte(payload)); err == nil {
		t.Fatal("expected oversized output/terminal to be rejected")
	}
}
