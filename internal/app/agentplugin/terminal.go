package agentplugin

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
)

func (p *Plugin) OpenTerminal(_ context.Context, s app.SessionRef, opts app.TerminalOpenOptions) (app.TerminalStream, error) {
	if opts.Cols < 0 || opts.Rows < 0 || opts.Cols > app.MaxTerminalDimension || opts.Rows > app.MaxTerminalDimension || (opts.Cols == 0) != (opts.Rows == 0) {
		return nil, errors.New("agentplugin: invalid terminal size")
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
}

func (t *pluginTerminal) Stream(ctx context.Context, send func(app.TerminalScreen) error) error {
	t.send = send
	t.p.terminals.Store(t.id, t)
	defer t.p.terminals.Delete(t.id)
	return t.p.call(ctx, "terminal-attach", &apppb.PluginTerminalAttach{
		Out:     t.id,
		Session: sessionOut(t.session),
		Cols:    uint32(t.opts.Cols),
		Rows:    uint32(t.opts.Rows),
		Observe: t.opts.Observe,
	}, &apppb.PluginEmpty{})
}

func (t *pluginTerminal) deliver(in *apppb.PluginTerminalOutput) error {
	if t.send == nil {
		return errors.New("agentplugin: terminal stream is not active")
	}
	return t.send(app.TerminalScreen{
		Data:    in.GetData(),
		Running: in.GetRunning(),
		Restart: in.GetRestart(),
		Shell:   in.GetShell(),
	})
}

func (t *pluginTerminal) Write(ctx context.Context, data []byte) error {
	if t.opts.Observe {
		return errors.New("agentplugin: terminal is in observe mode")
	}
	if len(data) > app.MaxTerminalInput {
		return errors.New("agentplugin: terminal input too large")
	}
	return t.p.call(ctx, "terminal-input", &apppb.PluginTerminalInput{Out: t.id, Data: data}, &apppb.PluginEmpty{})
}

func (t *pluginTerminal) Resize(ctx context.Context, cols, rows int, typing bool) error {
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
	return t.p.call(ctx, "terminal-release", &apppb.PluginTerminalRelease{Out: t.id}, &apppb.PluginEmpty{})
}

func (t *pluginTerminal) Stop(ctx context.Context) error {
	if t.opts.Observe {
		return errors.New("agentplugin: terminal is in observe mode")
	}
	return t.p.call(ctx, "terminal-stop", &apppb.PluginTerminalStop{Out: t.id}, &apppb.PluginEmpty{})
}

func (t *pluginTerminal) Close() error { return nil }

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
	cols, rows := in.GetCols(), in.GetRows()
	if out == "" || cols > app.MaxTerminalDimension || rows > app.MaxTerminalDimension || (cols == 0) != (rows == 0) {
		return nil, errors.New("agentplugin: invalid terminal attach request")
	}
	opts := app.TerminalOpenOptions{Cols: int(cols), Rows: int(rows), Observe: in.GetObserve()}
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
		shell := sc.Shell
		if len(shell) > app.MaxTerminalShellName {
			shell = shell[:app.MaxTerminalShellName]
		}
		if len(sc.Data) <= app.MaxTerminalOutput {
			return s.c.call(ctx, "output/terminal", &apppb.PluginTerminalOutput{
				Out:     out,
				Data:    sc.Data,
				Running: sc.Running,
				Restart: sc.Restart,
				Shell:   shell,
			}, &apppb.PluginEmpty{})
		}
		restart := sc.Restart
		for data := sc.Data; len(data) > 0; {
			n := min(len(data), app.MaxTerminalOutput)
			if err := s.c.call(ctx, "output/terminal", &apppb.PluginTerminalOutput{
				Out:     out,
				Data:    data[:n],
				Running: sc.Running,
				Restart: restart,
				Shell:   shell,
			}, &apppb.PluginEmpty{}); err != nil {
				return err
			}
			restart = false
			data = data[n:]
		}
		return nil
	})
	return &apppb.PluginEmpty{}, err
}

func (s *server) serveTerminalInput(ctx context.Context, in *apppb.PluginTerminalInput) (*apppb.PluginEmpty, error) {
	if len(in.GetData()) > app.MaxTerminalInput {
		return nil, errors.New("agentplugin: terminal input too large")
	}
	v, ok := s.terminals.Load(in.GetOut())
	if !ok {
		return nil, fmt.Errorf("agentplugin: no terminal open as %q", in.GetOut())
	}
	st := v.(servedTerminal)
	if st.observe {
		return nil, errors.New("agentplugin: terminal is in observe mode")
	}
	return &apppb.PluginEmpty{}, st.stream.Write(ctx, in.GetData())
}

func (s *server) serveTerminalResize(ctx context.Context, in *apppb.PluginTerminalResize) (*apppb.PluginEmpty, error) {
	cols, rows := in.GetCols(), in.GetRows()
	if cols < 1 || rows < 1 || cols > app.MaxTerminalDimension || rows > app.MaxTerminalDimension {
		return nil, errors.New("agentplugin: invalid terminal size")
	}
	v, ok := s.terminals.Load(in.GetOut())
	if !ok {
		return nil, fmt.Errorf("agentplugin: no terminal open as %q", in.GetOut())
	}
	return &apppb.PluginEmpty{}, v.(servedTerminal).stream.Resize(ctx, int(cols), int(rows), in.GetTyping())
}

func (s *server) serveTerminalRelease(ctx context.Context, in *apppb.PluginTerminalRelease) (*apppb.PluginEmpty, error) {
	v, ok := s.terminals.Load(in.GetOut())
	if !ok {
		return nil, fmt.Errorf("agentplugin: no terminal open as %q", in.GetOut())
	}
	return &apppb.PluginEmpty{}, v.(servedTerminal).stream.ReleaseSize(ctx)
}

func (s *server) serveTerminalStop(ctx context.Context, in *apppb.PluginTerminalStop) (*apppb.PluginEmpty, error) {
	v, ok := s.terminals.Load(in.GetOut())
	if !ok {
		return nil, fmt.Errorf("agentplugin: no terminal open as %q", in.GetOut())
	}
	st := v.(servedTerminal)
	if st.observe {
		return nil, errors.New("agentplugin: terminal is in observe mode")
	}
	return &apppb.PluginEmpty{}, st.stream.Stop(ctx)
}
