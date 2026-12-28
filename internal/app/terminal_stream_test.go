package app

import (
	"context"
	"errors"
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

type liveTerminalTestAgent struct {
	*gate
	mu      sync.Mutex
	streams []*liveTestStream
}

func (a *liveTerminalTestAgent) OpenTerminal(_ context.Context, s SessionRef, opts TerminalOpenOptions) (TerminalStream, error) {
	st := &liveTestStream{
		session:  s,
		opts:     opts,
		wrote:    make(chan []byte, 4),
		resized:  make(chan liveResize, 4),
		released: make(chan struct{}, 4),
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
	wrote     chan []byte
	resized   chan liveResize
	released  chan struct{}
	stopped   chan struct{}
	closed    chan struct{}
	stopOnce  sync.Once
	closeOnce sync.Once
	stopCount atomic.Int32
}

func (s *liveTestStream) Stream(ctx context.Context, send func(TerminalScreen) error) error {
	if err := send(TerminalScreen{Data: []byte("ready"), Running: true, Restart: true, Shell: "agy"}); err != nil {
		return err
	}
	for {
		select {
		case data := <-s.wrote:
			if err := send(TerminalScreen{Data: append([]byte("got:"), data...), Running: true, Shell: "agy"}); err != nil {
				return err
			}
		case <-s.stopped:
			return nil
		case <-ctx.Done():
			return context.Cause(ctx)
		}
	}
}

func (s *liveTestStream) Write(ctx context.Context, data []byte) error {
	cp := append([]byte(nil), data...)
	select {
	case s.wrote <- cp:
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
	openReq, err := proto.Marshal(&apppb.TerminalOpen{Session: sidA, Native: true, Cols: 96, Rows: 28})
	if err != nil {
		t.Fatal(err)
	}

	// Partial, out-of-range, or workspace observe requests are rejected.
	for _, bad := range []*apppb.TerminalOpen{
		{Session: sidA, Native: true, Cols: 80},
		{Session: sidA, Native: true, Rows: 24},
		{Session: sidA, Native: true, Cols: MaxTerminalDimension + 1, Rows: 24},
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
	if string(first.Data) != "ready" || !first.Running || !first.Restart || first.Shell != "agy" {
		t.Fatalf("initial screen = %+v", first)
	}

	// A second permanent device can attach concurrently in observe mode; writes are rejected.
	secondMember := peerOf(4, keywire.RoleMember)
	devices.stand(secondMember.Key.String(), "member")
	obsReq, _ := proto.Marshal(&apppb.TerminalOpen{Session: sidA, Native: true, Cols: 48, Rows: 20, Observe: true})
	chObs := newPipeChannel()
	doneObs := make(chan error, 1)
	go func() { doneObs <- f.app.viewTerminal(ctx, secondMember, obsReq, chObs) }()
	if sc := readScreen(chObs); string(sc.Data) != "ready" || !sc.Running {
		t.Fatalf("observe viewer initial screen = %+v", sc)
	}
	badWrite, _ := proto.Marshal(&apppb.TerminalInput{Action: &apppb.TerminalInput_Data{Data: []byte("blocked")}})
	chObs.toServer <- badWrite
	if err := <-doneObs; err == nil {
		t.Fatal("observe viewer write should be rejected")
	} else {
		var r *state.Rejection
		if !errors.As(err, &r) || r.Code != "invalid" {
			t.Fatalf("observe write err = %v, want invalid", err)
		}
	}

	// Typing resize + release + input forwarded cleanly to the first viewer's stream.
	sizeFrame, _ := proto.Marshal(&apppb.TerminalInput{Action: &apppb.TerminalInput_Size{Size: &apppb.TerminalSize{Cols: 110, Rows: 35, Typing: true}}})
	ch.toServer <- sizeFrame
	releaseFrame, _ := proto.Marshal(&apppb.TerminalInput{Action: &apppb.TerminalInput_Release{Release: true}})
	ch.toServer <- releaseFrame
	dataFrame, _ := proto.Marshal(&apppb.TerminalInput{Action: &apppb.TerminalInput_Data{Data: []byte("ping")}})
	ch.toServer <- dataFrame
	echo := readScreen(ch)
	if string(echo.Data) != "got:ping" {
		t.Fatalf("echo = %q, want got:ping", echo.Data)
	}

	liveAgent.mu.Lock()
	st1 := liveAgent.streams[0]
	stObs := liveAgent.streams[1]
	liveAgent.mu.Unlock()
	if st1.opts != (TerminalOpenOptions{Cols: 96, Rows: 28}) {
		t.Fatalf("initial opts = %+v, want {96 28 false}", st1.opts)
	}
	if !stObs.opts.Observe || stObs.opts.Cols != 48 || stObs.opts.Rows != 20 {
		t.Fatalf("observe opts = %+v", stObs.opts)
	}
	if got := <-st1.resized; got != (liveResize{cols: 110, rows: 35, typing: true}) {
		t.Fatalf("resize = %+v, want {110 35 true}", got)
	}
	select {
	case <-st1.released:
	case <-time.After(time.Second):
		t.Fatal("release frame did not reach stream")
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

	// Reattach and send Stop: Node emits final Running=false frame when Stream returns nil.
	ch2 := newPipeChannel()
	done2 := make(chan error, 1)
	go func() { done2 <- f.app.viewTerminal(ctx, member, openReq, ch2) }()
	_ = readScreen(ch2)
	stopFrame, _ := proto.Marshal(&apppb.TerminalInput{Action: &apppb.TerminalInput_Stop{Stop: true}})
	ch2.toServer <- stopFrame
	end := readScreen(ch2)
	if end.Running {
		t.Fatalf("expected running=false after stop, got %+v", end)
	}
	if err := <-done2; err != nil {
		t.Fatalf("stop err = %v, want nil", err)
	}

	// Archived session refuses live terminal attach.
	f.must("session.archive", &apppb.ArchiveSession{SessionId: sidA})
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
