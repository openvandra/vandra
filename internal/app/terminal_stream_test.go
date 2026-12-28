package app

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

type liveResize struct {
	cols, rows int
	typing     bool
}

type liveWrite struct {
	data      []byte
	automatic bool
}

type liveTerminalTestAgent struct {
	*gate
	mu      sync.Mutex
	streams []*liveTestStream
}

func (a *liveTerminalTestAgent) OpenTerminal(_ context.Context, s SessionRef, opts TerminalOpenOptions) (TerminalStream, error) {
	st := &liveTestStream{
		session:  s,
		opts:     opts,
		wrote:    make(chan liveWrite, 8),
		resized:  make(chan liveResize, 4),
		released: make(chan struct{}, 4),
		focused:  make(chan bool, 4),
		facts:    make(chan TerminalFacts, 4),
		puts:     make(chan File, 4),
		stopped:  make(chan struct{}),
		closed:   make(chan struct{}),
	}
	a.mu.Lock()
	a.streams = append(a.streams, st)
	a.mu.Unlock()
	return st, nil
}

type liveTestStream struct {
	session   SessionRef
	opts      TerminalOpenOptions
	wrote     chan liveWrite
	resized   chan liveResize
	released  chan struct{}
	focused   chan bool
	facts     chan TerminalFacts
	puts      chan File
	stopped   chan struct{}
	closed    chan struct{}
	stopOnce  sync.Once
	closeOnce sync.Once
	stopCount atomic.Int32
}

func (s *liveTestStream) Stream(ctx context.Context, send func(TerminalScreen) error) error {
	if err := send(TerminalScreen{
		Data:    []byte("ready"),
		Running: true,
		Restart: true,
		Shell:   "agy",
		Cols:    96,
		Rows:    28,
		Leader:  !s.opts.Observe,
	}); err != nil {
		return err
	}
	for {
		select {
		case w := <-s.wrote:
			prefix := "got:"
			if w.automatic {
				prefix = "auto:"
			}
			if err := send(TerminalScreen{Data: append([]byte(prefix), w.data...), Running: true, Shell: "agy"}); err != nil {
				return err
			}
		case <-s.stopped:
			sig := int32(15)
			return send(TerminalScreen{Running: false, Shell: "agy", Reason: "signaled", Signal: &sig})
		case <-ctx.Done():
			return context.Cause(ctx)
		}
	}
}

func (s *liveTestStream) Write(ctx context.Context, data []byte, automatic bool) error {
	cp := append([]byte(nil), data...)
	select {
	case s.wrote <- liveWrite{data: cp, automatic: automatic}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *liveTestStream) Resize(ctx context.Context, cols, rows int, typing bool) error {
	select {
	case s.resized <- liveResize{cols: cols, rows: rows, typing: typing}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *liveTestStream) ReleaseSize(ctx context.Context) error {
	select {
	case s.released <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *liveTestStream) Focus(ctx context.Context, focused bool) error {
	select {
	case s.focused <- focused:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *liveTestStream) UpdateFacts(ctx context.Context, facts TerminalFacts) error {
	select {
	case s.facts <- facts:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *liveTestStream) PutFile(ctx context.Context, file File) error {
	select {
	case s.puts <- file:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *liveTestStream) Stop(context.Context) error {
	s.stopCount.Add(1)
	s.stopOnce.Do(func() { close(s.stopped) })
	return nil
}

func (s *liveTestStream) Close() error {
	s.closeOnce.Do(func() { close(s.closed) })
	return nil
}

func TestPluginTerminalStreamSecurityAndLifecycle(t *testing.T) {
	devices := newFakeDevices()
	member, temporary := peerOf(1, keywire.RoleMember), peerOf(2, keywire.RoleMember)
	devices.stand(member.Key.String(), "member")
	devices.stand(temporary.Key.String(), "temporary")

	var liveAgent *liveTerminalTestAgent
	f := newFixtureWith(t, func(g *gate) Agent {
		liveAgent = &liveTerminalTestAgent{gate: g}
		return liveAgent
	}, func(a *App) {
		a.Devices = devices
		a.Uploads = filepath.Join(t.TempDir(), "uploads")
	})

	// Agent row publishes LiveTerminal=true without marking it terminal-only.
	if err := f.app.publishAgents(f.ctx); err != nil {
		t.Fatal(err)
	}
	row, ok, err := f.app.srv.Get(f.ctx, agents, "gate")
	if err != nil || !ok {
		t.Fatalf("get agent row: ok=%v err=%v", ok, err)
	}
	var ag apppb.Agent
	if err := proto.Unmarshal(row.Data, &ag); err != nil {
		t.Fatal(err)
	}
	if !ag.GetLiveTerminal() || ag.GetTerminal() {
		t.Fatalf("agent row: live_terminal=%v terminal=%v, want true/false", ag.GetLiveTerminal(), ag.GetTerminal())
	}

	// Regular conversation session (NativeTerminal=false).
	if err := f.doAs(member, "session.create", &apppb.CreateSession{Agent: "gate", Id: sidA, Cwd: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	openReq, err := proto.Marshal(&apppb.TerminalOpen{
		Session: sidA,
		Native:  true,
		Cols:    96,
		Rows:    28,
		History: 1500,
		Resumed: true,
		Display: &apppb.TerminalDisplay{Fg: "#e6e6e6", Bg: "#1a1a1a", Cursor: "#e6e6e6", CellWidth: 8, CellHeight: 16},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Partial, out-of-range, invalid display, or workspace observe requests are rejected.
	for _, bad := range []*apppb.TerminalOpen{
		{Session: sidA, Native: true, Cols: 80},
		{Session: sidA, Native: true, Rows: 24},
		{Session: sidA, Native: true, Cols: MaxTerminalDimension + 1, Rows: 24},
		{Session: sidA, Native: true, History: MaxTerminalHistory + 1},
		{Session: sidA, Native: true, Display: &apppb.TerminalDisplay{Fg: "red"}},
		{Session: sidA, Native: true, Display: &apppb.TerminalDisplay{CellWidth: 8}},
		{Session: sidA, Native: true, Display: &apppb.TerminalDisplay{CellWidth: MaxTerminalCellPixels + 1, CellHeight: 16}},
		{Session: sidA, Observe: true},
	} {
		b, _ := proto.Marshal(bad)
		err := f.app.viewTerminal(f.ctx, member, b, newPipeChannel())
		var r *state.Rejection
		if !errors.As(err, &r) || r.Code != "invalid" {
			t.Fatalf("bad open %+v: got %v, want invalid", bad, err)
		}
	}

	// Identity checks: temporary device, guest, unknown peer rejected.
	for _, peer := range []keywire.Peer{temporary, peerOf(3, keywire.RoleMember), peerOf(1, keywire.RoleGuest)} {
		err := asKeywire(f.app, peer, state.KindOpenChannel, "terminal.view", func() error {
			return f.app.viewTerminal(f.ctx, peer, openReq, newPipeChannel())
		})
		var r *state.Rejection
		if !errors.As(err, &r) || r.Code != "forbidden" {
			t.Fatalf("peer %v: got %v, want forbidden", peer, err)
		}
	}

	// Attach as permanent member.
	ctx, cancel := context.WithTimeout(f.ctx, 5*time.Second)
	defer cancel()
	ch := newPipeChannel()
	done := make(chan error, 1)
	go func() { done <- f.app.viewTerminal(ctx, member, openReq, ch) }()

	readScreen := func(c *pipeChannel) *apppb.TerminalScreen {
		t.Helper()
		select {
		case b := <-c.toClient:
			var sc apppb.TerminalScreen
			if err := proto.Unmarshal(b, &sc); err != nil {
				t.Fatal(err)
			}
			return &sc
		case <-ctx.Done():
			t.Fatal("timed out waiting for screen")
			return nil
		}
	}

	first := readScreen(ch)
	if string(first.Data) != "ready" || !first.Running || !first.Restart || first.Shell != "agy" || first.Cols != 96 || first.Rows != 28 || !first.Leader {
		t.Fatalf("initial screen = %+v", first)
	}

	// A second permanent device can attach concurrently in observe mode; mutating frames are rejected.
	pngBytes := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")
	shotBlob, err := f.app.keepUpload(f.ctx, pngBytes)
	if err != nil {
		t.Fatal(err)
	}
	secondMember := peerOf(4, keywire.RoleMember)
	devices.stand(secondMember.Key.String(), "member")
	obsReq, _ := proto.Marshal(&apppb.TerminalOpen{Session: sidA, Native: true, Cols: 48, Rows: 20, Observe: true})
	for _, blocked := range []*apppb.TerminalInput{
		{Action: &apppb.TerminalInput_Data{Data: []byte("blocked")}},
		{Action: &apppb.TerminalInput_Automatic{Automatic: []byte("\x1b[?1;2c")}},
		{Action: &apppb.TerminalInput_Focus{Focus: true}},
		{Action: &apppb.TerminalInput_Size{Size: &apppb.TerminalSize{Cols: 48, Rows: 20}}},
		{Action: &apppb.TerminalInput_Put{Put: &apppb.TerminalPut{Blob: shotBlob, Name: "shot.png"}}},
		{Action: &apppb.TerminalInput_Stop{Stop: true}},
	} {
		chObs := newPipeChannel()
		doneObs := make(chan error, 1)
		go func() { doneObs <- f.app.viewTerminal(ctx, secondMember, obsReq, chObs) }()
		if sc := readScreen(chObs); string(sc.Data) != "ready" || !sc.Running || sc.Leader {
			t.Fatalf("observe viewer initial screen = %+v", sc)
		}
		frame, _ := proto.Marshal(blocked)
		chObs.toServer <- frame
		if err := <-doneObs; err == nil {
			t.Fatalf("observe viewer action %T should be rejected", blocked.Action)
		} else {
			var r *state.Rejection
			if !errors.As(err, &r) || r.Code != "invalid" {
				t.Fatalf("observe action %T err = %v, want invalid", blocked.Action, err)
			}
		}
	}

	// Typing resize, release, focus, facts, automatic reply, and human input forwarded cleanly.
	sizeFrame, _ := proto.Marshal(&apppb.TerminalInput{Action: &apppb.TerminalInput_Size{Size: &apppb.TerminalSize{Cols: 110, Rows: 35, Typing: true}}})
	ch.toServer <- sizeFrame
	releaseFrame, _ := proto.Marshal(&apppb.TerminalInput{Action: &apppb.TerminalInput_Release{Release: true}})
	ch.toServer <- releaseFrame
	focusFrame, _ := proto.Marshal(&apppb.TerminalInput{Action: &apppb.TerminalInput_Focus{Focus: true}})
	ch.toServer <- focusFrame
	factsFrame, _ := proto.Marshal(&apppb.TerminalInput{Action: &apppb.TerminalInput_Facts{Facts: &apppb.TerminalFacts{
		Display: &apppb.TerminalDisplay{Fg: "#111111", Bg: "#ffffff", Cursor: "#111111", CellWidth: 9, CellHeight: 18},
		Cols:    110,
		Rows:    35,
	}}})
	ch.toServer <- factsFrame
	putFrame, _ := proto.Marshal(&apppb.TerminalInput{Action: &apppb.TerminalInput_Put{Put: &apppb.TerminalPut{Blob: shotBlob, Name: "shot.png"}}})
	ch.toServer <- putFrame
	autoFrame, _ := proto.Marshal(&apppb.TerminalInput{Action: &apppb.TerminalInput_Automatic{Automatic: []byte("\x1b[?1;2c")}})
	ch.toServer <- autoFrame
	if autoEcho := readScreen(ch); string(autoEcho.Data) != "auto:\x1b[?1;2c" {
		t.Fatalf("automatic echo = %q, want auto:\\x1b[?1;2c", autoEcho.Data)
	}
	dataFrame, _ := proto.Marshal(&apppb.TerminalInput{Action: &apppb.TerminalInput_Data{Data: []byte("ping")}})
	ch.toServer <- dataFrame
	echo := readScreen(ch)
	if string(echo.Data) != "got:ping" {
		t.Fatalf("echo = %q, want got:ping", echo.Data)
	}

	liveAgent.mu.Lock()
	st1 := liveAgent.streams[0]
	liveAgent.mu.Unlock()
	wantOpts := TerminalOpenOptions{
		Cols:    96,
		Rows:    28,
		History: 1500,
		Resumed: true,
		Display: TerminalDisplay{FG: "#e6e6e6", BG: "#1a1a1a", Cursor: "#e6e6e6", CellWidth: 8, CellHeight: 16},
	}
	if st1.opts != wantOpts {
		t.Fatalf("initial opts = %+v, want %+v", st1.opts, wantOpts)
	}
	if got := <-st1.resized; got != (liveResize{cols: 110, rows: 35, typing: true}) {
		t.Fatalf("resize = %+v, want {110 35 true}", got)
	}
	select {
	case <-st1.released:
	case <-time.After(time.Second):
		t.Fatal("release frame did not reach stream")
	}
	if gotFocus := <-st1.focused; !gotFocus {
		t.Fatalf("focus = %v, want true", gotFocus)
	}
	wantFacts := TerminalFacts{
		Display: TerminalDisplay{FG: "#111111", BG: "#ffffff", Cursor: "#111111", CellWidth: 9, CellHeight: 18},
		Cols:    110,
		Rows:    35,
	}
	if gotFacts := <-st1.facts; gotFacts != wantFacts {
		t.Fatalf("facts = %+v, want %+v", gotFacts, wantFacts)
	}
	gotPut := <-st1.puts
	if gotPut.Name != "shot.png" || gotPut.Size != int64(len(pngBytes)) || !strings.HasSuffix(gotPut.Path, string(os.PathSeparator)+"shot.png") {
		t.Fatalf("put file = %+v", gotPut)
	}
	if data, err := os.ReadFile(gotPut.Path); err != nil || string(data) != string(pngBytes) {
		t.Fatalf("staged put file read = %q err=%v", data, err)
	}
	// Oversized file (>8 MiB) rejected at stageTerminalPut boundary.
	bigBlob, err := f.app.keepUpload(f.ctx, make([]byte, MaxTerminalPutBytes+1))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.stageTerminalPut(bigBlob, "huge.png"); err == nil {
		t.Fatal("oversized terminal put should be rejected")
	} else {
		var r *state.Rejection
		if !errors.As(err, &r) || r.Code != "too_large" {
			t.Fatalf("oversized put err = %v, want too_large", err)
		}
	}

	// Closing viewer detaches cleanly without stopping the underlying process.
	close(ch.toServer)
	if err := <-done; err != nil {
		t.Fatalf("detach err = %v, want nil", err)
	}
	<-st1.closed
	if st1.stopCount.Load() != 0 {
		t.Fatalf("Stop called %d times on detach, want 0", st1.stopCount.Load())
	}

	// Reattach and send Stop: Node forwards structured end reason and exit code.
	ch2 := newPipeChannel()
	done2 := make(chan error, 1)
	go func() { done2 <- f.app.viewTerminal(ctx, member, openReq, ch2) }()
	_ = readScreen(ch2)
	stopFrame, _ := proto.Marshal(&apppb.TerminalInput{Action: &apppb.TerminalInput_Stop{Stop: true}})
	ch2.toServer <- stopFrame
	end := readScreen(ch2)
	if end.Running || end.Reason != "signaled" || end.Signal == nil || *end.Signal != 15 {
		t.Fatalf("expected signaled(15) exit screen after stop, got %+v", end)
	}
	if err := <-done2; err != nil {
		t.Fatalf("stop err = %v, want nil", err)
	}

	// Archiving disconnects already-attached plugin terminal viewers and rejects new ones.
	retireCtx, stopRetire := context.WithCancel(ctx)
	defer stopRetire()
	go f.app.retireArchivedTerminals(retireCtx)
	ch3 := newPipeChannel()
	done3 := make(chan error, 1)
	go func() { done3 <- f.app.viewTerminal(ctx, member, openReq, ch3) }()
	_ = readScreen(ch3)
	f.must("session.archive", &apppb.ArchiveSession{SessionId: sidA})
	select {
	case err := <-done3:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("active viewer archive err = %v, want context.Canceled", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("active plugin terminal viewer was not disconnected on archive")
	}

	err = f.app.viewTerminal(ctx, member, openReq, newPipeChannel())
	var r *state.Rejection
	if !errors.As(err, &r) || r.Code != "invalid" {
		t.Fatalf("archived attach err = %v, want invalid", err)
	}
}

func TestSessionWithoutLiveTerminalRejected(t *testing.T) {
	devices := newFakeDevices()
	member := peerOf(1, keywire.RoleMember)
	devices.stand(member.Key.String(), "member")
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) { a.Devices = devices })
	if err := f.doAs(member, "session.create", &apppb.CreateSession{Agent: "gate", Id: sidA, Cwd: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	openReq, _ := proto.Marshal(&apppb.TerminalOpen{Session: sidA, Native: true})
	err := f.app.viewTerminal(f.ctx, member, openReq, newPipeChannel())
	var r *state.Rejection
	if !errors.As(err, &r) || r.Code != "invalid" {
		t.Fatalf("non-streaming agent err = %v, want invalid", err)
	}
}

func TestPluginTerminalBoundsAndFallbackClose(t *testing.T) {
	// 1. Viewer limit is enforced atomically per session and released on untrack.
	var track pluginTerminalTrack
	cancels := make([]func(), 0, MaxTerminalViewers)
	for range MaxTerminalViewers {
		_, untrack, ok := track.add(sidA, func() {})
		if !ok {
			t.Fatal("expected viewer slot within MaxTerminalViewers")
		}
		cancels = append(cancels, untrack)
	}
	if _, _, ok := track.add(sidA, func() {}); ok {
		t.Fatal("expected viewer beyond MaxTerminalViewers to be rejected")
	}
	cancels[0]()
	if _, untrack, ok := track.add(sidA, func() {}); !ok {
		t.Fatal("expected viewer slot to be freed after untrack")
	} else {
		untrack()
	}

	// 2. Oversized shell label is rejected before forwarding to viewers.
	chBad := newPipeChannel()
	badStream := &staticTerminalStream{screens: []TerminalScreen{{
		Running: true,
		Shell:   strings.Repeat("x", MaxTerminalShellName+1),
	}}}
	if err := followPluginTerminal(t.Context(), badStream, false, chBad, nil, nil, nil); err == nil {
		t.Fatal("expected oversized shell label to fail")
	}

	// 3. When a stream ends without a final stopped screen, fallback stopped screen is delivered.
	chEnd := newPipeChannel()
	endStream := &staticTerminalStream{screens: []TerminalScreen{{
		Data:    []byte("hi"),
		Running: true,
	}}}
	done := make(chan error, 1)
	go func() {
		done <- followPluginTerminal(t.Context(), endStream, false, chEnd, nil, nil, nil)
	}()
	var first, fallback apppb.TerminalScreen
	select {
	case b := <-chEnd.toClient:
		if err := proto.Unmarshal(b, &first); err != nil || !first.Running {
			t.Fatalf("first screen = (%+v, %v), want running", &first, err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for first screen")
	}
	select {
	case b := <-chEnd.toClient:
		if err := proto.Unmarshal(b, &fallback); err != nil || fallback.Running {
			t.Fatalf("fallback screen = (%+v, %v), want running=false", &fallback, err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for fallback screen")
	}
	if err := <-done; err != nil {
		t.Fatalf("followPluginTerminal err = %v", err)
	}
}

type staticTerminalStream struct {
	screens []TerminalScreen
}

func (s *staticTerminalStream) Stream(_ context.Context, send func(TerminalScreen) error) error {
	for _, sc := range s.screens {
		if err := send(sc); err != nil {
			return err
		}
	}
	return nil
}
func (*staticTerminalStream) Write(context.Context, []byte, bool) error        { return nil }
func (*staticTerminalStream) Resize(context.Context, int, int, bool) error     { return nil }
func (*staticTerminalStream) ReleaseSize(context.Context) error                { return nil }
func (*staticTerminalStream) Focus(context.Context, bool) error                { return nil }
func (*staticTerminalStream) UpdateFacts(context.Context, TerminalFacts) error { return nil }
func (*staticTerminalStream) PutFile(context.Context, File) error              { return nil }
func (*staticTerminalStream) Stop(context.Context) error                       { return nil }
func (*staticTerminalStream) Close() error                                     { return nil }

func TestWorkspaceShellForwardsAutomaticInput(t *testing.T) {
	s := &shell{input: make(chan []byte, 1), done: make(chan struct{})}
	ch := newPipeChannel()
	frame, err := proto.Marshal(&apppb.TerminalInput{
		Action: &apppb.TerminalInput_Automatic{Automatic: []byte("\x1b[?1;2c")},
	})
	if err != nil {
		t.Fatal(err)
	}
	ch.toServer <- frame
	close(ch.toServer)
	if err := s.receiveWithStage(t.Context(), ch, nil); !errors.Is(err, io.EOF) {
		t.Fatalf("receiveWithStage err = %v, want io.EOF", err)
	}
	select {
	case got := <-s.input:
		if string(got) != "\x1b[?1;2c" {
			t.Fatalf("automatic input = %q, want DA reply", got)
		}
	default:
		t.Fatal("automatic input was dropped instead of forwarded to PTY")
	}

	if got := shellQuoteTerminalPathFor(`C:\work\shot.png`, "windows"); got != `C:\work\shot.png ` {
		t.Fatalf("windows simple path = %q", got)
	}
	if got := shellQuoteTerminalPathFor(`C:\work dir\shot.png`, "windows"); got != `"C:\work dir\shot.png" ` {
		t.Fatalf("windows spaced path = %q", got)
	}
	if got := shellQuoteTerminalPathFor(`/tmp/my file's.png`, "darwin"); got != `'/tmp/my file'\''s.png' ` {
		t.Fatalf("posix quoted path = %q", got)
	}
}

func TestPluginTerminalAuthorizesAutomaticAndStop(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	var authErr, stopAuthErr atomic.Pointer[error]
	authorize := func(context.Context) error {
		if p := authErr.Load(); p != nil {
			return *p
		}
		return nil
	}
	authorizeStop := func(context.Context) error {
		if p := stopAuthErr.Load(); p != nil {
			return *p
		}
		return nil
	}

	// 1. Revoked account blocks Automatic input without forwarding.
	t.Run("automatic rejected on revoked account", func(t *testing.T) {
		stream := &liveTestStream{
			wrote:    make(chan liveWrite, 4),
			resized:  make(chan liveResize, 4),
			released: make(chan struct{}, 4),
			focused:  make(chan bool, 4),
			facts:    make(chan TerminalFacts, 4),
			puts:     make(chan File, 4),
			stopped:  make(chan struct{}),
			closed:   make(chan struct{}),
		}
		ch := newPipeChannel()
		done := make(chan error, 1)
		go func() { done <- followPluginTerminal(ctx, stream, false, ch, nil, authorize, authorizeStop) }()

		select {
		case <-ch.toClient:
		case <-ctx.Done():
			t.Fatal("timed out waiting for initial screen")
		}

		revoked := error(&state.Rejection{Code: "forbidden", Message: "account revoked"})
		authErr.Store(&revoked)
		defer authErr.Store(nil)

		frame, err := proto.Marshal(&apppb.TerminalInput{Action: &apppb.TerminalInput_Automatic{Automatic: []byte("\x1b[?1;2c")}})
		if err != nil {
			t.Fatal(err)
		}
		ch.toServer <- frame

		select {
		case err := <-done:
			var r *state.Rejection
			if !errors.As(err, &r) || r.Code != "forbidden" {
				t.Fatalf("automatic err = %v, want forbidden", err)
			}
		case <-ctx.Done():
			t.Fatal("timed out waiting for automatic rejection")
		}
		select {
		case w := <-stream.wrote:
			t.Fatalf("Write forwarded despite revoked policy: %+v", w)
		default:
		}
	})

	// 2. Stop remains allowed after account revocation so owners can terminate live processes.
	t.Run("stop allowed after account revocation", func(t *testing.T) {
		stream := &liveTestStream{
			wrote:    make(chan liveWrite, 4),
			resized:  make(chan liveResize, 4),
			released: make(chan struct{}, 4),
			focused:  make(chan bool, 4),
			facts:    make(chan TerminalFacts, 4),
			puts:     make(chan File, 4),
			stopped:  make(chan struct{}),
			closed:   make(chan struct{}),
		}
		ch := newPipeChannel()
		done := make(chan error, 1)
		go func() { done <- followPluginTerminal(ctx, stream, false, ch, nil, authorize, authorizeStop) }()

		select {
		case <-ch.toClient:
		case <-ctx.Done():
			t.Fatal("timed out waiting for initial screen")
		}

		revoked := error(&state.Rejection{Code: "forbidden", Message: "account revoked"})
		authErr.Store(&revoked)
		defer authErr.Store(nil)

		frame, err := proto.Marshal(&apppb.TerminalInput{Action: &apppb.TerminalInput_Stop{Stop: true}})
		if err != nil {
			t.Fatal(err)
		}
		ch.toServer <- frame

		select {
		case <-ch.toClient:
		case <-ctx.Done():
			t.Fatal("timed out waiting for stopped screen")
		}
		if err := <-done; err != nil {
			t.Fatalf("stop after revocation err = %v, want nil", err)
		}
		if stream.stopCount.Load() != 1 {
			t.Fatalf("stopCount = %d, want 1", stream.stopCount.Load())
		}
	})

	// 3. Archived session still rejects Stop.
	t.Run("stop rejected when session archived", func(t *testing.T) {
		stream := &liveTestStream{
			wrote:    make(chan liveWrite, 4),
			resized:  make(chan liveResize, 4),
			released: make(chan struct{}, 4),
			focused:  make(chan bool, 4),
			facts:    make(chan TerminalFacts, 4),
			puts:     make(chan File, 4),
			stopped:  make(chan struct{}),
			closed:   make(chan struct{}),
		}
		ch := newPipeChannel()
		done := make(chan error, 1)
		go func() { done <- followPluginTerminal(ctx, stream, false, ch, nil, authorize, authorizeStop) }()

		select {
		case <-ch.toClient:
		case <-ctx.Done():
			t.Fatal("timed out waiting for initial screen")
		}

		archived := invalid("session is archived")
		stopAuthErr.Store(&archived)
		defer stopAuthErr.Store(nil)

		frame, err := proto.Marshal(&apppb.TerminalInput{Action: &apppb.TerminalInput_Stop{Stop: true}})
		if err != nil {
			t.Fatal(err)
		}
		ch.toServer <- frame

		select {
		case err := <-done:
			var r *state.Rejection
			if !errors.As(err, &r) || r.Code != "invalid" {
				t.Fatalf("archived stop err = %v, want invalid", err)
			}
		case <-ctx.Done():
			t.Fatal("timed out waiting for archived stop rejection")
		}
		if stream.stopCount.Load() != 0 {
			t.Fatalf("Stop forwarded on archived session: %d", stream.stopCount.Load())
		}
	})
}

type liveAccountTerminalAgent struct {
	*localAccountGate
	live *liveTerminalTestAgent
}

func (a *liveAccountTerminalAgent) AccountSwitchSupported() bool { return true }
func (a *liveAccountTerminalAgent) AccountTransfer(context.Context, string, string, string) error {
	return nil
}
func (a *liveAccountTerminalAgent) AccountTransferFinish(context.Context, string, string, string, bool) error {
	return nil
}

func (a *liveAccountTerminalAgent) OpenTerminal(ctx context.Context, s SessionRef, opts TerminalOpenOptions) (TerminalStream, error) {
	return a.live.OpenTerminal(ctx, s, opts)
}

func TestPluginTerminalLocalAccountReservation(t *testing.T) {
	devices := newFakeDevices()
	member := peerOf(1, keywire.RoleMember)
	devices.stand(member.Key.String(), "member")

	var liveAgent *liveTerminalTestAgent
	f := newFixtureWith(t, func(g *gate) Agent {
		liveAgent = &liveTerminalTestAgent{gate: g}
		lg := newLocalAccountGate(g)
		// Keep background account probes from flipping the seeded account to signed out mid-test.
		lg.probeFn = func(_ context.Context, _ string, _ bool) (*apppb.PluginAccountProbeResult, error) {
			return &apppb.PluginAccountProbeResult{
				Account: &apppb.AgentAccount{Email: "user@example.com"},
			}, nil
		}
		return &liveAccountTerminalAgent{localAccountGate: lg, live: liveAgent}
	}, func(a *App) {
		a.Devices = devices
	})

	const acctID = "aaaaaaaaaaaaaaaaaaaaaaaaaa"
	if err := f.app.srv.Update(f.ctx, func(tx state.Tx) error {
		return putProto(tx, providers, acctID, &apppb.Provider{
			Id:      acctID,
			Name:    "Local Account",
			Kind:    apppb.ProviderKind_PROVIDER_KIND_AGENT_ACCOUNT,
			Agent:   "gate",
			State:   apppb.AgentState_AGENT_STATE_READY,
			Account: &apppb.AgentAccount{Email: "user@example.com"},
		})
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.doAs(member, "session.create", &apppb.CreateSession{
		Agent:    "gate",
		Id:       sidA,
		Cwd:      t.TempDir(),
		Provider: acctID,
	}); err != nil {
		t.Fatal(err)
	}

	openReq, _ := proto.Marshal(&apppb.TerminalOpen{Session: sidA, Native: true, Cols: 80, Rows: 24})

	// 1. Account maintenance (sign-in or deletion) blocks opening a plugin terminal.
	if err := f.app.beginAccountSignIn(acctID); err != nil {
		t.Fatal(err)
	}
	err := f.app.viewTerminal(f.ctx, member, openReq, newPipeChannel())
	var r *state.Rejection
	if !errors.As(err, &r) || r.Code != "busy" {
		t.Fatalf("open during sign-in err = %v, want busy", err)
	}
	f.app.endAccountSignIn(acctID)

	if err := f.app.beginAccountDelete(acctID); err != nil {
		t.Fatal(err)
	}
	err = f.app.viewTerminal(f.ctx, member, openReq, newPipeChannel())
	if !errors.As(err, &r) || r.Code != "busy" {
		t.Fatalf("open during delete err = %v, want busy", err)
	}
	f.app.endAccountDelete(acctID)

	// 2. An open plugin terminal blocks sign-in, deletion, and account switching.
	ctx, cancel := context.WithTimeout(f.ctx, 5*time.Second)
	defer cancel()
	ch := newPipeChannel()
	done := make(chan error, 1)
	go func() { done <- f.app.viewTerminal(ctx, member, openReq, ch) }()
	select {
	case <-ch.toClient:
	case <-ctx.Done():
		t.Fatal("timed out waiting for initial screen")
	}

	if err := f.app.beginAccountSignIn(acctID); !errors.As(err, &r) || r.Code != "busy" {
		t.Fatalf("sign-in during open terminal err = %v, want busy", err)
	}
	if err := f.app.beginAccountDelete(acctID); !errors.As(err, &r) || r.Code != "busy" {
		t.Fatalf("delete during open terminal err = %v, want busy", err)
	}
	if err := f.app.beginAccountSwitch(sidA, acctID, ""); !errors.As(err, &r) || r.Code != "busy" {
		t.Fatalf("switch during open terminal err = %v, want busy", err)
	}

	// 3. Closing the viewer releases the account reservation cleanly.
	close(ch.toServer)
	if err := <-done; err != nil {
		t.Fatalf("close viewer err = %v", err)
	}
	if err := f.app.beginAccountDelete(acctID); err != nil {
		t.Fatalf("delete after terminal close err = %v, want nil", err)
	}
	f.app.endAccountDelete(acctID)

	// 4. Default-provider session cannot open a plugin terminal while switching accounts.
	if err := f.doAs(member, "session.create", &apppb.CreateSession{
		Agent: "gate",
		Id:    sidB,
		Cwd:   t.TempDir(),
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.app.beginAccountSwitch(sidB, "", acctID); err != nil {
		t.Fatal(err)
	}
	openB, _ := proto.Marshal(&apppb.TerminalOpen{Session: sidB, Native: true, Cols: 80, Rows: 24})
	err = f.app.viewTerminal(f.ctx, member, openB, newPipeChannel())
	if !errors.As(err, &r) || r.Code != "busy" {
		t.Fatalf("open default-provider terminal during switch err = %v, want busy", err)
	}
	f.app.endAccountSwitch(sidB, "", acctID)

	// 5. Zero-turn session (Turns == 0, Native == "") rejects provider change while a plugin terminal is open and succeeds once closed.
	chZero := newPipeChannel()
	doneZero := make(chan error, 1)
	go func() { doneZero <- f.app.viewTerminal(ctx, member, openB, chZero) }()
	select {
	case <-chZero.toClient:
	case <-ctx.Done():
		t.Fatal("timed out waiting for zero-turn sidB initial screen")
	}
	prov := acctID
	if err := f.doAs(member, "session.update", &apppb.UpdateSession{SessionId: sidB, Provider: &prov}); !errors.As(err, &r) || r.Code != "busy" {
		t.Fatalf("zero-turn switch with open terminal err = %v, want busy", err)
	}
	// Tool/agent updateFor path must also reject zero-turn provider changes while a plugin terminal is open.
	if err := f.app.srv.Update(f.ctx, func(tx state.Tx) error {
		_, err := f.app.updateFor(tx, starter{uri: f.app.sessionURI(sidB)}, sidB, updateArgs{Provider: &prov})
		return err
	}); !errors.As(err, &r) || r.Code != "busy" {
		t.Fatalf("updateFor zero-turn switch with open terminal err = %v, want busy", err)
	}
	close(chZero.toServer)
	if err := <-doneZero; err != nil {
		t.Fatalf("close zero-turn sidB viewer err = %v", err)
	}
	if err := f.doAs(member, "session.update", &apppb.UpdateSession{SessionId: sidB, Provider: &prov}); err != nil {
		t.Fatalf("zero-turn switch after terminal close err = %v, want nil", err)
	}
	// Reset sidB provider back to default before testing the Turns > 0, Native == "" direct switch branch.
	emptyProv := ""
	if err := f.doAs(member, "session.update", &apppb.UpdateSession{SessionId: sidB, Provider: &emptyProv}); err != nil {
		t.Fatal(err)
	}

	// 6. Direct switch path (Turns > 0, Native == "") rejects while a plugin terminal is open and succeeds once closed.
	if err := f.app.srv.Update(f.ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, sidB)
		if err != nil {
			return err
		}
		s.Turns = 1
		return putProto(tx, sessions, sidB, s)
	}); err != nil {
		t.Fatal(err)
	}
	chB := newPipeChannel()
	doneB := make(chan error, 1)
	go func() { doneB <- f.app.viewTerminal(ctx, member, openB, chB) }()
	select {
	case <-chB.toClient:
	case <-ctx.Done():
		t.Fatal("timed out waiting for sidB initial screen")
	}
	if err := f.doAs(member, "session.update", &apppb.UpdateSession{SessionId: sidB, Provider: &prov}); !errors.As(err, &r) || r.Code != "busy" {
		t.Fatalf("no-native direct switch with open terminal err = %v, want busy", err)
	}
	close(chB.toServer)
	if err := <-doneB; err != nil {
		t.Fatalf("close sidB viewer err = %v", err)
	}
	if err := f.doAs(member, "session.update", &apppb.UpdateSession{SessionId: sidB, Provider: &prov}); err != nil {
		t.Fatalf("no-native direct switch after terminal close err = %v, want nil", err)
	}
}

func TestPluginTerminalReconcileArchivedViewers(t *testing.T) {
	devices := newFakeDevices()
	member := peerOf(1, keywire.RoleMember)
	devices.stand(member.Key.String(), "member")

	f := newFixtureWith(t, func(g *gate) Agent {
		return &liveTerminalTestAgent{gate: g}
	}, func(a *App) {
		a.Devices = devices
	})
	if err := f.doAs(member, "session.create", &apppb.CreateSession{Agent: "gate", Id: sidA, Cwd: t.TempDir()}); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(f.ctx, 5*time.Second)
	defer cancel()
	openReq, _ := proto.Marshal(&apppb.TerminalOpen{Session: sidA, Native: true, Cols: 80, Rows: 24})
	ch := newPipeChannel()
	done := make(chan error, 1)
	go func() { done <- f.app.viewTerminal(ctx, member, openReq, ch) }()
	select {
	case <-ch.toClient:
	case <-ctx.Done():
		t.Fatal("timed out waiting for initial screen")
	}

	// Archive directly in state while no watch loop is running, then reconcile as resubscription does.
	if err := f.app.srv.Update(ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, sidA)
		if err != nil {
			return err
		}
		return f.app.unlistOnly(tx, s)
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.app.reconcileArchivedPluginTerminals(ctx); err != nil {
		t.Fatalf("reconcileArchivedPluginTerminals err = %v", err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("reconcile archived err = %v, want context.Canceled", err)
		}
	case <-ctx.Done():
		t.Fatal("reconcileArchivedPluginTerminals did not disconnect active viewer")
	}

	// Restore and open a viewer, then immediately archive+unarchive without any
	// watcher running: the pre-archive viewer must still be disconnected while
	// a viewer opened after restore stays attached.
	f.must("session.unarchive", &apppb.UnarchiveSession{SessionId: sidA})
	chPre := newPipeChannel()
	donePre := make(chan error, 1)
	go func() { donePre <- f.app.viewTerminal(ctx, member, openReq, chPre) }()
	select {
	case <-chPre.toClient:
	case <-ctx.Done():
		t.Fatal("timed out waiting for pre-archive viewer screen")
	}
	f.must("session.archive", &apppb.ArchiveSession{SessionId: sidA})
	f.must("session.unarchive", &apppb.UnarchiveSession{SessionId: sidA})
	select {
	case err := <-donePre:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("coalesced archive+restore err = %v, want context.Canceled", err)
		}
	case <-ctx.Done():
		t.Fatal("pre-archive viewer survived coalesced archive+restore")
	}
	chPost := newPipeChannel()
	donePost := make(chan error, 1)
	go func() { donePost <- f.app.viewTerminal(ctx, member, openReq, chPost) }()
	select {
	case <-chPost.toClient:
	case <-ctx.Done():
		t.Fatal("timed out waiting for post-restore viewer screen")
	}
	close(chPost.toServer)
	if err := <-donePost; err != nil {
		t.Fatalf("post-restore viewer err = %v, want nil", err)
	}

	// Retiring at an archive version disconnects pre-archive viewers (even after
	// restore) without disconnecting viewers opened at or after restore.
	var track pluginTerminalTrack
	var oldCanceled, newCanceled, raceCanceled atomic.Bool
	oldID, untrackOld, ok := track.add(sidA, func() { oldCanceled.Store(true) })
	if !ok || !track.setVersion(sidA, oldID, 1) {
		t.Fatal("add/bind old viewer failed")
	}
	defer untrackOld()
	newID, untrackNew, ok := track.add(sidA, func() { newCanceled.Store(true) })
	if !ok || !track.setVersion(sidA, newID, 3) {
		t.Fatal("add/bind new viewer failed")
	}
	defer untrackNew()
	raceID, untrackRace, ok := track.add(sidA, func() { raceCanceled.Store(true) })
	if !ok {
		t.Fatal("add unbound viewer failed")
	}
	defer untrackRace()

	track.retireBefore(sidA, 2)
	if !oldCanceled.Load() || newCanceled.Load() || !track.has(sidA) {
		t.Fatalf("retireBefore(2) old=%v new=%v has=%v, want true/false/true", oldCanceled.Load(), newCanceled.Load(), track.has(sidA))
	}
	// An unbound viewer that opened at version 1 while archive v2 arrived is rejected on setVersion.
	if track.setVersion(sidA, raceID, 1) || !raceCanceled.Load() {
		t.Fatalf("setVersion(1) after pending archive v2 should cancel viewer")
	}

	// A viewer registered before archive tx that completes authorization after
	// restore (openSeq > archiveSeq) must survive retireBeforeSeq.
	var seqTrack pluginTerminalTrack
	var preAuthCanceled, postRestoreCanceled atomic.Bool
	preID, untrackPre, ok := seqTrack.add(sidA, func() { preAuthCanceled.Store(true) })
	if !ok || !seqTrack.bindTxSeq(sidA, preID) {
		t.Fatal("add/bind pre-archive viewer failed")
	}
	defer untrackPre()
	lateID, untrackLate, ok := seqTrack.add(sidA, func() { postRestoreCanceled.Store(true) })
	if !ok {
		t.Fatal("add late-authorizing viewer failed")
	}
	defer untrackLate()
	archiveSeq := seqTrack.nextSeq()
	if !seqTrack.bindTxSeq(sidA, lateID) {
		t.Fatal("bindTxSeq after archive failed")
	}
	seqTrack.retireBeforeSeq(sidA, archiveSeq)
	if !preAuthCanceled.Load() || postRestoreCanceled.Load() || !seqTrack.has(sidA) {
		t.Fatalf("retireBeforeSeq pre=%v late=%v has=%v, want true/false/true", preAuthCanceled.Load(), postRestoreCanceled.Load(), seqTrack.has(sidA))
	}
	// A retired viewer stays tracked until untrack runs after stream close.
	untrackLate()
	if !seqTrack.has(sidA) {
		t.Fatal("retired viewer should stay tracked until untrack runs")
	}
	untrackPre()
	if seqTrack.has(sidA) {
		t.Fatal("session should be untracked once retired viewer finishes closing")
	}
}
