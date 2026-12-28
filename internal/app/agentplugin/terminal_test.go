package agentplugin

import (
	"bytes"
	"context"
	"errors"
	"io"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
)

type resizeEvent struct {
	cols, rows int
	typing     bool
}

type writeEvent struct {
	data      []byte
	automatic bool
}

type fakeTermAgent struct {
	testAgent
	mu      sync.Mutex
	streams []*fakeTermStream
	initial []byte
}

func (a *fakeTermAgent) OpenTerminal(_ context.Context, s app.SessionRef, opts app.TerminalOpenOptions) (app.TerminalStream, error) {
	st := &fakeTermStream{
		session:  s,
		opts:     opts,
		initial:  a.initial,
		wrote:    make(chan writeEvent, 8),
		resized:  make(chan resizeEvent, 4),
		released: make(chan struct{}, 4),
		focused:  make(chan bool, 4),
		facts:    make(chan app.TerminalFacts, 4),
		puts:     make(chan app.File, 4),
		stopped:  make(chan struct{}),
		closed:   make(chan struct{}),
	}
	a.mu.Lock()
	a.streams = append(a.streams, st)
	a.mu.Unlock()
	return st, nil
}

type fakeTermStream struct {
	session app.SessionRef
	opts    app.TerminalOpenOptions
	initial []byte

	wrote    chan writeEvent
	resized  chan resizeEvent
	released chan struct{}
	focused  chan bool
	facts    chan app.TerminalFacts
	puts     chan app.File
	stopped  chan struct{}
	closed   chan struct{}

	stopOnce  sync.Once
	closeOnce sync.Once
	stopCount atomic.Int32
}

func (s *fakeTermStream) Stream(ctx context.Context, send func(app.TerminalScreen) error) error {
	if err := send(app.TerminalScreen{
		Data:    s.initial,
		Running: true,
		Restart: true,
		Shell:   "agy",
		Cols:    80,
		Rows:    24,
		Leader:  !s.opts.Observe,
	}); err != nil {
		return err
	}
	for {
		select {
		case w := <-s.wrote:
			prefix := "echo:"
			if w.automatic {
				prefix = "auto:"
			}
			if err := send(app.TerminalScreen{Data: append([]byte(prefix), w.data...), Running: true, Shell: "agy"}); err != nil {
				return err
			}
		case <-s.stopped:
			code := int32(130)
			sig := int32(2)
			return send(app.TerminalScreen{Running: false, Shell: "agy", Reason: "exited", ExitCode: &code, Signal: &sig})
		case <-ctx.Done():
			return context.Cause(ctx)
		}
	}
}

func (s *fakeTermStream) Write(ctx context.Context, data []byte, automatic bool) error {
	cp := append([]byte(nil), data...)
	select {
	case s.wrote <- writeEvent{data: cp, automatic: automatic}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *fakeTermStream) Resize(ctx context.Context, cols, rows int, typing bool) error {
	select {
	case s.resized <- resizeEvent{cols: cols, rows: rows, typing: typing}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *fakeTermStream) ReleaseSize(ctx context.Context) error {
	select {
	case s.released <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *fakeTermStream) Focus(ctx context.Context, focused bool) error {
	select {
	case s.focused <- focused:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *fakeTermStream) UpdateFacts(ctx context.Context, facts app.TerminalFacts) error {
	select {
	case s.facts <- facts:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *fakeTermStream) PutFile(ctx context.Context, file app.File) error {
	select {
	case s.puts <- file:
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
	openOpts := app.TerminalOpenOptions{
		Cols:    80,
		Rows:    24,
		History: 1500,
		Resumed: true,
		Display: app.TerminalDisplay{FG: "#ffffff", BG: "#000000", Cursor: "#ffffff", CellWidth: 8, CellHeight: 16},
	}
	stream, err := p.OpenTerminal(attachCtx, app.SessionRef{ID: "s1", Native: "n1"}, openOpts)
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

	var firstChunk, secondChunk app.TerminalScreen
	for i := 0; got.Len() < len(big); i++ {
		var sc app.TerminalScreen
		select {
		case sc = <-screens:
		case err := <-done:
			t.Fatalf("stream ended before all output: %v", err)
		case <-ctx.Done():
			t.Fatalf("timed out waiting for output: %v", ctx.Err())
		}
		switch i {
		case 0:
			firstChunk = sc
		case 1:
			secondChunk = sc
		}
		if !sc.Running || sc.Shell != "agy" {
			t.Fatalf("unexpected initial screen: running=%v shell=%q", sc.Running, sc.Shell)
		}
		got.Write(sc.Data)
	}
	if !firstChunk.Restart || secondChunk.Restart {
		t.Fatalf("restart flags = (%v, %v), want (true, false)", firstChunk.Restart, secondChunk.Restart)
	}
	if firstChunk.Cols != 80 || firstChunk.Rows != 24 || !firstChunk.Leader || secondChunk.Cols != 0 || secondChunk.Rows != 0 {
		t.Fatalf("chunk size notices = (%dx%d leader=%v, %dx%d), want (80x24 leader=true, 0x0)",
			firstChunk.Cols, firstChunk.Rows, firstChunk.Leader, secondChunk.Cols, secondChunk.Rows)
	}
	if !bytes.Equal(got.Bytes(), big) {
		t.Fatalf("reconstructed %d bytes, want %d", got.Len(), len(big))
	}

	// Reject out-of-bounds input, resize, and display facts.
	if err := stream.Write(attachCtx, make([]byte, app.MaxTerminalInput+1), false); err == nil {
		t.Fatal("oversized Write should fail")
	}
	if err := stream.Resize(attachCtx, 0, 24, false); err == nil {
		t.Fatal("zero-col Resize should fail")
	}
	if err := stream.Resize(attachCtx, app.MaxTerminalDimension+1, 24, false); err == nil {
		t.Fatal("oversized Resize should fail")
	}
	if err := stream.UpdateFacts(attachCtx, app.TerminalFacts{Display: app.TerminalDisplay{FG: "bad"}}); err == nil {
		t.Fatal("invalid color UpdateFacts should fail")
	}
	if err := stream.PutFile(attachCtx, app.File{Path: "relative.png", Name: "relative.png", Size: 4}); err == nil {
		t.Fatal("relative path PutFile should fail")
	}
	if err := stream.PutFile(attachCtx, app.File{Path: "/tmp/huge.png", Name: "huge.png", Size: app.MaxTerminalPutBytes + 1}); err == nil {
		t.Fatal("oversized PutFile should fail")
	}

	// Working input (human + automatic), typing resize, focus, facts, and release.
	if err := stream.Resize(attachCtx, 120, 40, true); err != nil {
		t.Fatalf("Resize: %v", err)
	}
	if err := stream.ReleaseSize(attachCtx); err != nil {
		t.Fatalf("ReleaseSize: %v", err)
	}
	if err := stream.Focus(attachCtx, true); err != nil {
		t.Fatalf("Focus: %v", err)
	}
	wantFacts := app.TerminalFacts{
		Display: app.TerminalDisplay{FG: "#111111", BG: "#fefefe", Cursor: "#111111", CellWidth: 9, CellHeight: 18},
		Cols:    120,
		Rows:    40,
	}
	if err := stream.UpdateFacts(attachCtx, wantFacts); err != nil {
		t.Fatalf("UpdateFacts: %v", err)
	}
	wantPut := app.File{Path: "/tmp/shot.png", Name: "shot.png", MediaType: "image/png", Size: 12}
	if err := stream.PutFile(attachCtx, wantPut); err != nil {
		t.Fatalf("PutFile: %v", err)
	}
	nextScreen := func(what string) app.TerminalScreen {
		t.Helper()
		select {
		case sc := <-screens:
			return sc
		case err := <-done:
			t.Fatalf("stream ended before %s: %v", what, err)
		case <-ctx.Done():
			t.Fatalf("timed out waiting for %s: %v", what, ctx.Err())
		}
		return app.TerminalScreen{}
	}
	if err := stream.Write(attachCtx, []byte("\x1b[?1;2c"), true); err != nil {
		t.Fatalf("automatic Write: %v", err)
	}
	if autoEcho := nextScreen("automatic echo"); string(autoEcho.Data) != "auto:\x1b[?1;2c" {
		t.Fatalf("automatic echo = %q, want auto:\\x1b[?1;2c", autoEcho.Data)
	}
	if err := stream.Write(attachCtx, []byte("hello"), false); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if echo := nextScreen("echo"); string(echo.Data) != "echo:hello" {
		t.Fatalf("echo = %q, want echo:hello", echo.Data)
	}

	agent.mu.Lock()
	first := agent.streams[0]
	agent.mu.Unlock()
	if gotSize := <-first.resized; gotSize != (resizeEvent{cols: 120, rows: 40, typing: true}) {
		t.Fatalf("resized = %+v, want {120 40 true}", gotSize)
	}
	select {
	case <-first.released:
	case <-time.After(time.Second):
		t.Fatal("ReleaseSize did not reach plugin stream")
	}
	if gotFocus := <-first.focused; !gotFocus {
		t.Fatalf("Focus = %v, want true", gotFocus)
	}
	if gotFacts := <-first.facts; gotFacts != wantFacts {
		t.Fatalf("Facts = %+v, want %+v", gotFacts, wantFacts)
	}
	if gotPut := <-first.puts; gotPut != wantPut {
		t.Fatalf("PutFile = %+v, want %+v", gotPut, wantPut)
	}
	if first.session.ID != "s1" || first.session.Native != "n1" || first.opts != openOpts {
		t.Fatalf("unexpected open params: session=%+v opts=%+v", first.session, first.opts)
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

	// 2. Observe mode delivers screens while rejecting all mutating operations.
	obsCtx, obsDetach := context.WithCancel(ctx)
	obsStream, err := p.OpenTerminal(obsCtx, app.SessionRef{ID: "s1", Native: "n1"}, app.TerminalOpenOptions{Cols: 80, Rows: 24, Observe: true})
	if err != nil {
		t.Fatalf("observe OpenTerminal: %v", err)
	}
	defer func() { _ = obsStream.Close() }()
	obsScreens := make(chan app.TerminalScreen, 8)
	obsDone := make(chan error, 1)
	go func() {
		obsDone <- obsStream.Stream(obsCtx, func(sc app.TerminalScreen) error {
			obsScreens <- sc
			return nil
		})
	}()
	if sc := <-obsScreens; sc.Leader {
		t.Fatal("observer must not be leader")
	}
	if err := obsStream.Write(obsCtx, []byte("no"), false); err == nil {
		t.Fatal("Write in observe mode should fail")
	}
	if err := obsStream.Write(obsCtx, []byte("\x1b[?1;2c"), true); err == nil {
		t.Fatal("automatic Write in observe mode should fail")
	}
	if err := obsStream.Resize(obsCtx, 80, 24, false); err == nil {
		t.Fatal("Resize in observe mode should fail")
	}
	if err := obsStream.Focus(obsCtx, true); err == nil {
		t.Fatal("Focus in observe mode should fail")
	}
	if err := obsStream.UpdateFacts(obsCtx, wantFacts); err == nil {
		t.Fatal("UpdateFacts in observe mode should fail")
	}
	if err := obsStream.PutFile(obsCtx, wantPut); err == nil {
		t.Fatal("PutFile in observe mode should fail")
	}
	if err := obsStream.Stop(obsCtx); err == nil {
		t.Fatal("Stop in observe mode should fail")
	}
	obsDetach()
	if err := <-obsDone; !errors.Is(err, context.Canceled) {
		t.Fatalf("observe detach err = %v, want context.Canceled", err)
	}

	// 3. Explicit Stop() ends cleanly with structured reason and exit code.
	stream2, err := p.OpenTerminal(ctx, app.SessionRef{ID: "s1", Native: "n1"}, app.TerminalOpenOptions{Cols: 90, Rows: 30})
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
	var end app.TerminalScreen
	var sawEnd bool
	for len(screens2) > 0 {
		if sc := <-screens2; !sc.Running {
			end, sawEnd = sc, true
		}
	}
	if !sawEnd || end.Reason != "exited" || end.ExitCode == nil || *end.ExitCode != 130 || end.Signal == nil || *end.Signal != 2 {
		t.Fatalf("expected final exited(130, sig=2) screen after Stop, got sawEnd=%v sc=%+v", sawEnd, end)
	}
}

func TestTerminalOutputRejectsOversizedFrame(t *testing.T) {
	p := &Plugin{name: "bounds"}
	var delivered []string
	pt := &pluginTerminal{
		p:  p,
		id: "1",
		send: func(sc app.TerminalScreen) error {
			delivered = append(delivered, string(sc.Data))
			return nil
		},
	}
	p.terminals.Store("1", pt)

	// Valid frame reaches the registered callback.
	h, err := p.arrive("output/terminal", []byte(`{"out":"1","data":"b2s=","running":true}`), true)
	if err != nil {
		t.Fatalf("valid arrive err = %v", err)
	}
	if _, err := h(t.Context(), "output/terminal", nil); err != nil {
		t.Fatalf("valid handle err = %v", err)
	}
	if len(delivered) != 1 || delivered[0] != "ok" {
		t.Fatalf("delivered = %v, want [ok]", delivered)
	}

	cases := []struct {
		name    string
		payload string
	}{
		{"oversized_data", `{"out":"1","data":"` + string(bytes.Repeat([]byte("A"), ((app.MaxTerminalOutput+16)/3)*4)) + `","running":true}`},
		{"oversized_shell", `{"out":"1","shell":"` + string(bytes.Repeat([]byte("s"), app.MaxTerminalShellName+1)) + `","running":true}`},
		{"oversized_reason", `{"out":"1","reason":"` + string(bytes.Repeat([]byte("r"), app.MaxTerminalReason+1)) + `","running":false}`},
		{"oversized_cols", `{"out":"1","cols":1001,"rows":24,"running":true}`},
		{"half_zero_size", `{"out":"1","cols":80,"rows":0,"running":true}`},
	}
	for _, tc := range cases {
		if _, err := p.arrive("output/terminal", []byte(tc.payload), true); err == nil {
			t.Fatalf("%s: expected invalid output/terminal to be rejected", tc.name)
		}
	}
	if len(delivered) != 1 {
		t.Fatalf("rejected frames invoked callback: delivered=%v", delivered)
	}
}

func TestTerminalOutputPreservesWireOrderAndUTF8Truncation(t *testing.T) {
	p := &Plugin{name: "order"}
	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	var got []string
	var mu sync.Mutex
	pt := &pluginTerminal{
		p:  p,
		id: "1",
		send: func(sc app.TerminalScreen) error {
			if string(sc.Data) == "A" {
				close(firstStarted)
				<-releaseFirst
			}
			mu.Lock()
			got = append(got, string(sc.Data))
			mu.Unlock()
			return nil
		},
	}
	p.terminals.Store("1", pt)

	hA, err := p.arrive("output/terminal", []byte(`{"out":"1","data":"QQ==","running":true}`), true)
	if err != nil {
		t.Fatal(err)
	}
	hB, err := p.arrive("output/terminal", []byte(`{"out":"1","data":"Qg==","running":true}`), true)
	if err != nil {
		t.Fatal(err)
	}
	doneA := make(chan error, 1)
	doneB := make(chan error, 1)
	go func() { _, err := hA(t.Context(), "output/terminal", nil); doneA <- err }()
	<-firstStarted
	go func() { _, err := hB(t.Context(), "output/terminal", nil); doneB <- err }()
	time.Sleep(20 * time.Millisecond)
	close(releaseFirst)
	if err := <-doneA; err != nil {
		t.Fatalf("hA err = %v", err)
	}
	if err := <-doneB; err != nil {
		t.Fatalf("hB err = %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 2 || got[0] != "A" || got[1] != "B" {
		t.Fatalf("wire order = %v, want [A B]", got)
	}

	// UTF-8 boundary truncation must never split a multibyte rune.
	s := strings.Repeat("a", app.MaxTerminalShellName-1) + "é"
	cut := truncateUTF8(s, app.MaxTerminalShellName)
	if len(cut) != app.MaxTerminalShellName-1 || !utf8.ValidString(cut) {
		t.Fatalf("truncateUTF8 produced len=%d valid=%v", len(cut), utf8.ValidString(cut))
	}

	// Close() detaches an active viewer without stopping the terminal.
	var canceled atomic.Bool
	ptClose := &pluginTerminal{
		p:      p,
		id:     "close-test",
		cancel: func() { canceled.Store(true) },
	}
	if err := ptClose.Close(); err != nil {
		t.Fatalf("Close err = %v", err)
	}
	if !canceled.Load() {
		t.Fatal("Close did not cancel active viewer")
	}
}
