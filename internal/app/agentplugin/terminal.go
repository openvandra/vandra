package agentplugin

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
)

const (
	maxTerminalDimension = 1000
	maxTerminalShellName = 256
)

func (p *Plugin) OpenTerminal(_ context.Context, s app.SessionRef, cols, rows int) (app.TerminalStream, error) {
	if cols < 0 || rows < 0 || cols > maxTerminalDimension || rows > maxTerminalDimension {
		return nil, errors.New("agentplugin: invalid terminal size")
	}
	id := strconv.FormatInt(p.nextOut.Add(1), 10)
	return &pluginTerminal{p: p, id: id, session: s, cols: cols, rows: rows}, nil
}

type pluginTerminal struct {
	p       *Plugin
	id      string
	session app.SessionRef
	cols    int
	rows    int
	send    func(app.TerminalScreen) error
}

func (t *pluginTerminal) Stream(ctx context.Context, send func(app.TerminalScreen) error) error {
	t.send = send
	t.p.terminals.Store(t.id, t)
	defer t.p.terminals.Delete(t.id)
	return t.p.call(ctx, "terminal-attach", &apppb.PluginTerminalAttach{
		Out:     t.id,
		Session: sessionOut(t.session),
		Cols:    uint32(t.cols),
		Rows:    uint32(t.rows),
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
	if len(data) > app.MaxTerminalInput {
		return errors.New("agentplugin: terminal input too large")
	}
	return t.p.call(ctx, "terminal-input", &apppb.PluginTerminalInput{Out: t.id, Data: data}, &apppb.PluginEmpty{})
}

func (t *pluginTerminal) Resize(ctx context.Context, cols, rows int) error {
	if cols < 1 || rows < 1 || cols > maxTerminalDimension || rows > maxTerminalDimension {
		return errors.New("agentplugin: invalid terminal size")
	}
	return t.p.call(ctx, "terminal-resize", &apppb.PluginTerminalResize{Out: t.id, Cols: uint32(cols), Rows: uint32(rows)}, &apppb.PluginEmpty{})
}

func (t *pluginTerminal) Stop(ctx context.Context) error {
	return t.p.call(ctx, "terminal-stop", &apppb.PluginTerminalStop{Out: t.id}, &apppb.PluginEmpty{})
}

func (t *pluginTerminal) Close() error { return nil }

func (s *server) serveTerminalAttach(ctx context.Context, a app.Agent, in *apppb.PluginTerminalAttach) (*apppb.PluginEmpty, error) {
	ts, ok := a.(app.TerminalStreamer)
	if !ok {
		return nil, fmt.Errorf("%w: terminal-attach", errNotFound)
	}
	out := in.GetOut()
	if out == "" || in.GetCols() > maxTerminalDimension || in.GetRows() > maxTerminalDimension {
		return nil, errors.New("agentplugin: invalid terminal attach request")
	}
	stream, err := ts.OpenTerminal(ctx, sessionIn(in.GetSession()), int(in.GetCols()), int(in.GetRows()))
	if err != nil {
		return nil, err
	}
	if _, exists := s.terminals.LoadOrStore(out, stream); exists {
		_ = stream.Close()
		return nil, fmt.Errorf("agentplugin: terminal %q already open", out)
	}
	defer func() {
		s.terminals.Delete(out)
		_ = stream.Close()
	}()
	err = stream.Stream(ctx, func(sc app.TerminalScreen) error {
		shell := sc.Shell
		if len(shell) > maxTerminalShellName {
			shell = shell[:maxTerminalShellName]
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
	return &apppb.PluginEmpty{}, v.(app.TerminalStream).Write(ctx, in.GetData())
}

func (s *server) serveTerminalResize(ctx context.Context, in *apppb.PluginTerminalResize) (*apppb.PluginEmpty, error) {
	cols, rows := in.GetCols(), in.GetRows()
	if cols < 1 || rows < 1 || cols > maxTerminalDimension || rows > maxTerminalDimension {
		return nil, errors.New("agentplugin: invalid terminal size")
	}
	v, ok := s.terminals.Load(in.GetOut())
	if !ok {
		return nil, fmt.Errorf("agentplugin: no terminal open as %q", in.GetOut())
	}
	return &apppb.PluginEmpty{}, v.(app.TerminalStream).Resize(ctx, int(cols), int(rows))
}

func (s *server) serveTerminalStop(ctx context.Context, in *apppb.PluginTerminalStop) (*apppb.PluginEmpty, error) {
	v, ok := s.terminals.Load(in.GetOut())
	if !ok {
		return nil, fmt.Errorf("agentplugin: no terminal open as %q", in.GetOut())
	}
	return &apppb.PluginEmpty{}, v.(app.TerminalStream).Stop(ctx)
}
