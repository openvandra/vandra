package agentplugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	// maxTerminalPendingOutputs bounds concurrent unacknowledged output/terminal
	// frames queued per attachment for wire-order delivery.
	maxTerminalPendingOutputs = 64
)

// ErrTerminalDetachTimeout is returned by Stream when a plugin does not
// acknowledge terminal-attach cancellation within terminalDetachGrace.
var ErrTerminalDetachTimeout = errors.New("agentplugin: terminal attach did not acknowledge detach")

// terminalDetachGrace bounds how long Stream waits for a plugin to acknowledge
// cancellation of terminal-attach before releasing local viewer state.
var terminalDetachGrace = 2 * time.Second

func (p *Plugin) OpenTerminal(_ context.Context, s app.SessionRef, opts app.TerminalOpenOptions) (app.TerminalStream, error) {
	if err := app.ValidateTerminalOpenOptions(opts); err != nil {
		return nil, fmt.Errorf("agentplugin: %w", err)
	}
	id := strconv.FormatInt(p.nextOut.Add(1), 10)
	return &pluginTerminal{p: p, id: id, session: s, opts: opts}, nil
}

type pluginTerminal struct {
	p       *Plugin
	id      string
	session app.SessionRef
	opts    app.TerminalOpenOptions
	send    func(app.TerminalScreen) error

	mu     sync.Mutex
	cancel context.CancelFunc
	closed bool

	orderMu sync.Mutex
	tail    chan struct{}
	pending int
}

func (t *pluginTerminal) enqueue() (prev, next chan struct{}, ok bool) {
	t.orderMu.Lock()
	defer t.orderMu.Unlock()
	if t.pending >= maxTerminalPendingOutputs {
		return nil, nil, false
	}
	t.pending++
	prev = t.tail
	next = make(chan struct{})
	t.tail = next
	return prev, next, true
}

func (t *pluginTerminal) finish(next chan struct{}) {
	t.orderMu.Lock()
	t.pending--
	if t.tail == next {
		t.tail = nil
	}
	t.orderMu.Unlock()
	close(next)
}

func (t *pluginTerminal) drain() {
	t.orderMu.Lock()
	tail := t.tail
	t.orderMu.Unlock()
	if tail != nil {
		<-tail
	}
}

func validateTerminalOutput(in *apppb.PluginTerminalOutput) error {
	cols, rows := in.GetCols(), in.GetRows()
	if len(in.GetData()) > app.MaxTerminalOutput ||
		len(in.GetShell()) > app.MaxTerminalShellName ||
		len(in.GetReason()) > app.MaxTerminalReason ||
		cols > app.MaxTerminalDimension ||
		rows > app.MaxTerminalDimension ||
		(cols == 0) != (rows == 0) {
		return errors.New("agentplugin: terminal output exceeds limit")
	}
	return nil
}

// arriveTerminalOutput validates and orders output/terminal on the single wire
// reader goroutine before concurrent RPC handler goroutines execute.
func (p *Plugin) arriveTerminalOutput(params json.RawMessage) (handler, error) {
	var in apppb.PluginTerminalOutput
	if err := decode(params, &in); err != nil {
		return nil, err
	}
	if err := validateTerminalOutput(&in); err != nil {
		return nil, err
	}
	v, ok := p.terminals.Load(in.GetOut())
	if !ok {
		return nil, fmt.Errorf("agentplugin: no terminal open as %q", in.GetOut())
	}
	pt := v.(*pluginTerminal)
	prev, next, ok := pt.enqueue()
	if !ok {
		return nil, errors.New("agentplugin: too many concurrent terminal outputs")
	}
	return func(ctx context.Context, _ string, _ json.RawMessage) (proto.Message, error) {
		if prev != nil {
			select {
			case <-prev:
			case <-ctx.Done():
				// Preserve predecessor ordering so later queued outputs never bypass
				// an earlier delivery that is still in progress.
				go func() {
					<-prev
					pt.finish(next)
				}()
				return nil, context.Cause(ctx)
			}
		}
		defer pt.finish(next)
		return &apppb.PluginEmpty{}, pt.deliver(&in)
	}, nil
}

func (t *pluginTerminal) Stream(ctx context.Context, send func(app.TerminalScreen) error) error {
	streamCtx, streamCancel := context.WithCancel(ctx)
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		streamCancel()
		return context.Canceled
	}
	t.send = send
	t.cancel = streamCancel
	t.mu.Unlock()

	t.p.terminals.Store(t.id, t)
	defer func() {
		t.p.terminals.Delete(t.id)
		streamCancel()
	}()

	done := make(chan error, 1)
	go func() {
		done <- t.p.call(streamCtx, "terminal-attach", &apppb.PluginTerminalAttach{
			Out:     t.id,
			Session: sessionOut(t.session),
			Cols:    uint32(t.opts.Cols),
			Rows:    uint32(t.opts.Rows),
			Observe: t.opts.Observe,
			History: uint32(t.opts.History),
			Resumed: t.opts.Resumed,
			Display: terminalDisplayOut(t.opts.Display),
		}, &apppb.PluginEmpty{})
	}()

	select {
	case err := <-done:
		// Wait for any already-queued wire-ordered output/terminal frames
		// to finish delivering before reporting attach completion.
		t.drain()
		return err
	case <-streamCtx.Done():
		// Give the plugin a bounded grace window to acknowledge $/cancel
		// before releasing local viewer and generation resources.
		timer := time.NewTimer(terminalDetachGrace)
		defer timer.Stop()
		select {
		case err := <-done:
			return err
		case <-timer.C:
			return ErrTerminalDetachTimeout
		}
	}
}

func (t *pluginTerminal) deliver(in *apppb.PluginTerminalOutput) error {
	t.mu.Lock()
	send := t.send
	closed := t.closed
	t.mu.Unlock()
	if send == nil || closed {
		return errors.New("agentplugin: terminal stream is not active")
	}
	return send(app.TerminalScreen{
		Data:     in.GetData(),
		Running:  in.GetRunning(),
		Restart:  in.GetRestart(),
		Shell:    in.GetShell(),
		Cols:     int(in.GetCols()),
		Rows:     int(in.GetRows()),
		Leader:   in.GetLeader(),
		Reason:   in.GetReason(),
		ExitCode: in.ExitCode,
		Signal:   in.Signal,
	})
}

func (t *pluginTerminal) Write(ctx context.Context, data []byte, automatic bool) error {
	if t.opts.Observe {
		return errors.New("agentplugin: terminal is in observe mode")
	}
	if len(data) > app.MaxTerminalInput {
		return errors.New("agentplugin: terminal input too large")
	}
	return t.p.call(ctx, "terminal-input", &apppb.PluginTerminalInput{
		Out:       t.id,
		Data:      data,
		Automatic: automatic,
	}, &apppb.PluginEmpty{})
}

func (t *pluginTerminal) Resize(ctx context.Context, cols, rows int, typing bool) error {
	if t.opts.Observe {
		return errors.New("agentplugin: terminal is in observe mode")
	}
	if cols < 1 || rows < 1 || cols > app.MaxTerminalDimension || rows > app.MaxTerminalDimension {
		return errors.New("agentplugin: invalid terminal size")
	}
	return t.p.call(ctx, "terminal-resize", &apppb.PluginTerminalResize{
		Out:    t.id,
		Cols:   uint32(cols),
		Rows:   uint32(rows),
		Typing: typing,
	}, &apppb.PluginEmpty{})
}

func (t *pluginTerminal) ReleaseSize(ctx context.Context) error {
	if t.opts.Observe {
		return errors.New("agentplugin: terminal is in observe mode")
	}
	return t.p.call(ctx, "terminal-release", &apppb.PluginTerminalRelease{Out: t.id}, &apppb.PluginEmpty{})
}

func (t *pluginTerminal) Focus(ctx context.Context, focused bool) error {
	if t.opts.Observe {
		return errors.New("agentplugin: terminal is in observe mode")
	}
	return t.p.call(ctx, "terminal-focus", &apppb.PluginTerminalFocus{
		Out:     t.id,
		Focused: focused,
	}, &apppb.PluginEmpty{})
}

func (t *pluginTerminal) UpdateFacts(ctx context.Context, facts app.TerminalFacts) error {
	if t.opts.Observe {
		return errors.New("agentplugin: terminal is in observe mode")
	}
	if err := app.ValidateTerminalFacts(facts); err != nil {
		return fmt.Errorf("agentplugin: %w", err)
	}
	return t.p.call(ctx, "terminal-facts", &apppb.PluginTerminalFacts{
		Out:     t.id,
		Display: terminalDisplayOut(facts.Display),
		Cols:    uint32(facts.Cols),
		Rows:    uint32(facts.Rows),
	}, &apppb.PluginEmpty{})
}

func (t *pluginTerminal) PutFile(ctx context.Context, file app.File) error {
	if t.opts.Observe {
		return errors.New("agentplugin: terminal is in observe mode")
	}
	if !filepath.IsAbs(file.Path) || file.Name == "" || file.Size < 0 || file.Size > app.MaxTerminalPutBytes {
		return errors.New("agentplugin: invalid terminal file")
	}
	return t.p.call(ctx, "terminal-put", &apppb.PluginTerminalPut{
		Out:       t.id,
		Path:      file.Path,
		Name:      file.Name,
		MediaType: file.MediaType,
		Size:      file.Size,
	}, &apppb.PluginEmpty{})
}

func (t *pluginTerminal) Stop(ctx context.Context) error {
	if t.opts.Observe {
		return errors.New("agentplugin: terminal is in observe mode")
	}
	return t.p.call(ctx, "terminal-stop", &apppb.PluginTerminalStop{Out: t.id}, &apppb.PluginEmpty{})
}

func (t *pluginTerminal) Close() error {
	t.mu.Lock()
	t.closed = true
	cancel := t.cancel
	t.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return nil
}

func truncateUTF8(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}
	return s[:limit]
}

func terminalDisplayOut(d app.TerminalDisplay) *apppb.TerminalDisplay {
	if d == (app.TerminalDisplay{}) {
		return nil
	}
	return &apppb.TerminalDisplay{
		Fg:         d.FG,
		Bg:         d.BG,
		Cursor:     d.Cursor,
		CellWidth:  uint32(d.CellWidth),
		CellHeight: uint32(d.CellHeight),
	}
}

func terminalDisplayIn(d *apppb.TerminalDisplay) app.TerminalDisplay {
	if d == nil {
		return app.TerminalDisplay{}
	}
	return app.TerminalDisplay{
		FG:         d.GetFg(),
		BG:         d.GetBg(),
		Cursor:     d.GetCursor(),
		CellWidth:  int(d.GetCellWidth()),
		CellHeight: int(d.GetCellHeight()),
	}
}

type servedTerminal struct {
	stream  app.TerminalStream
	observe bool
}

func (s *server) serveTerminalAttach(ctx context.Context, a app.Agent, in *apppb.PluginTerminalAttach) (*apppb.PluginEmpty, error) {
	ts, ok := a.(app.TerminalStreamer)
	if !ok {
		return nil, fmt.Errorf("%w: terminal-attach", errNotFound)
	}
	out := in.GetOut()
	if out == "" {
		return nil, errors.New("agentplugin: invalid terminal attach request")
	}
	opts := app.TerminalOpenOptions{
		Cols:    int(in.GetCols()),
		Rows:    int(in.GetRows()),
		Observe: in.GetObserve(),
		History: int(in.GetHistory()),
		Resumed: in.GetResumed(),
		Display: terminalDisplayIn(in.GetDisplay()),
	}
	if err := app.ValidateTerminalOpenOptions(opts); err != nil {
		return nil, fmt.Errorf("agentplugin: %w", err)
	}
	stream, err := ts.OpenTerminal(ctx, sessionIn(in.GetSession()), opts)
	if err != nil {
		return nil, err
	}
	if _, exists := s.terminals.LoadOrStore(out, servedTerminal{stream: stream, observe: opts.Observe}); exists {
		_ = stream.Close()
		return nil, fmt.Errorf("agentplugin: terminal %q already open", out)
	}
	defer func() {
		s.terminals.Delete(out)
		_ = stream.Close()
	}()
	err = stream.Stream(ctx, func(sc app.TerminalScreen) error {
		if sc.Cols < 0 || sc.Rows < 0 || sc.Cols > app.MaxTerminalDimension || sc.Rows > app.MaxTerminalDimension || (sc.Cols == 0) != (sc.Rows == 0) {
			return errors.New("agentplugin: invalid terminal screen size")
		}
		shell := truncateUTF8(sc.Shell, app.MaxTerminalShellName)
		reason := truncateUTF8(sc.Reason, app.MaxTerminalReason)
		if len(sc.Data) <= app.MaxTerminalOutput {
			return s.c.call(ctx, "output/terminal", &apppb.PluginTerminalOutput{
				Out:      out,
				Data:     sc.Data,
				Running:  sc.Running,
				Restart:  sc.Restart,
				Shell:    shell,
				Cols:     uint32(sc.Cols),
				Rows:     uint32(sc.Rows),
				Leader:   sc.Leader,
				Reason:   reason,
				ExitCode: sc.ExitCode,
				Signal:   sc.Signal,
			}, &apppb.PluginEmpty{})
		}
		restart := sc.Restart
		cols, rows, leader := uint32(sc.Cols), uint32(sc.Rows), sc.Leader
		for data := sc.Data; len(data) > 0; {
			n := min(len(data), app.MaxTerminalOutput)
			last := n == len(data)
			msg := &apppb.PluginTerminalOutput{
				Out:     out,
				Data:    data[:n],
				Running: sc.Running || !last,
				Restart: restart,
				Shell:   shell,
				Cols:    cols,
				Rows:    rows,
				Leader:  leader,
			}
			if last {
				msg.Reason = reason
				msg.ExitCode = sc.ExitCode
				msg.Signal = sc.Signal
			}
			if err := s.c.call(ctx, "output/terminal", msg, &apppb.PluginEmpty{}); err != nil {
				return err
			}
			restart, cols, rows, leader = false, 0, 0, false
			data = data[n:]
		}
		return nil
	})
	return &apppb.PluginEmpty{}, err
}

func (s *server) loadServedTerminal(out string) (servedTerminal, error) {
	v, ok := s.terminals.Load(out)
	if !ok {
		return servedTerminal{}, fmt.Errorf("agentplugin: no terminal open as %q", out)
	}
	return v.(servedTerminal), nil
}

func (s *server) serveTerminalInput(ctx context.Context, in *apppb.PluginTerminalInput) (*apppb.PluginEmpty, error) {
	if len(in.GetData()) > app.MaxTerminalInput {
		return nil, errors.New("agentplugin: terminal input too large")
	}
	st, err := s.loadServedTerminal(in.GetOut())
	if err != nil {
		return nil, err
	}
	if st.observe {
		return nil, errors.New("agentplugin: terminal is in observe mode")
	}
	return &apppb.PluginEmpty{}, st.stream.Write(ctx, in.GetData(), in.GetAutomatic())
}

func (s *server) serveTerminalResize(ctx context.Context, in *apppb.PluginTerminalResize) (*apppb.PluginEmpty, error) {
	cols, rows := in.GetCols(), in.GetRows()
	if cols < 1 || rows < 1 || cols > app.MaxTerminalDimension || rows > app.MaxTerminalDimension {
		return nil, errors.New("agentplugin: invalid terminal size")
	}
	st, err := s.loadServedTerminal(in.GetOut())
	if err != nil {
		return nil, err
	}
	if st.observe {
		return nil, errors.New("agentplugin: terminal is in observe mode")
	}
	return &apppb.PluginEmpty{}, st.stream.Resize(ctx, int(cols), int(rows), in.GetTyping())
}

func (s *server) serveTerminalRelease(ctx context.Context, in *apppb.PluginTerminalRelease) (*apppb.PluginEmpty, error) {
	st, err := s.loadServedTerminal(in.GetOut())
	if err != nil {
		return nil, err
	}
	if st.observe {
		return nil, errors.New("agentplugin: terminal is in observe mode")
	}
	return &apppb.PluginEmpty{}, st.stream.ReleaseSize(ctx)
}

func (s *server) serveTerminalFocus(ctx context.Context, in *apppb.PluginTerminalFocus) (*apppb.PluginEmpty, error) {
	st, err := s.loadServedTerminal(in.GetOut())
	if err != nil {
		return nil, err
	}
	if st.observe {
		return nil, errors.New("agentplugin: terminal is in observe mode")
	}
	return &apppb.PluginEmpty{}, st.stream.Focus(ctx, in.GetFocused())
}

func (s *server) serveTerminalFacts(ctx context.Context, in *apppb.PluginTerminalFacts) (*apppb.PluginEmpty, error) {
	facts := app.TerminalFacts{
		Display: terminalDisplayIn(in.GetDisplay()),
		Cols:    int(in.GetCols()),
		Rows:    int(in.GetRows()),
	}
	if err := app.ValidateTerminalFacts(facts); err != nil {
		return nil, fmt.Errorf("agentplugin: %w", err)
	}
	st, err := s.loadServedTerminal(in.GetOut())
	if err != nil {
		return nil, err
	}
	if st.observe {
		return nil, errors.New("agentplugin: terminal is in observe mode")
	}
	return &apppb.PluginEmpty{}, st.stream.UpdateFacts(ctx, facts)
}

func (s *server) serveTerminalPut(ctx context.Context, in *apppb.PluginTerminalPut) (*apppb.PluginEmpty, error) {
	if !filepath.IsAbs(in.GetPath()) || in.GetName() == "" || in.GetSize() < 0 || in.GetSize() > app.MaxTerminalPutBytes {
		return nil, errors.New("agentplugin: invalid terminal file")
	}
	st, err := s.loadServedTerminal(in.GetOut())
	if err != nil {
		return nil, err
	}
	if st.observe {
		return nil, errors.New("agentplugin: terminal is in observe mode")
	}
	return &apppb.PluginEmpty{}, st.stream.PutFile(ctx, app.File{
		Path:      in.GetPath(),
		Name:      in.GetName(),
		MediaType: in.GetMediaType(),
		Size:      in.GetSize(),
	})
}

func (s *server) serveTerminalStop(ctx context.Context, in *apppb.PluginTerminalStop) (*apppb.PluginEmpty, error) {
	st, err := s.loadServedTerminal(in.GetOut())
	if err != nil {
		return nil, err
	}
	if st.observe {
		return nil, errors.New("agentplugin: terminal is in observe mode")
	}
	return &apppb.PluginEmpty{}, st.stream.Stop(ctx)
}
