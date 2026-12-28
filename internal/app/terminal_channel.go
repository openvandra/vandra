package app

import (
	"context"
	"errors"
	"io"
	"strings"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func (a *App) terminalDevice(peer keywire.Peer) bool {
	if !device(peer) || a.Devices == nil {
		return false
	}
	member, temporary := a.Devices.Standing(peer.Key.String())
	return member && !temporary
}

func (a *App) viewTerminal(ctx context.Context, peer keywire.Peer, payload []byte, ch state.Channel) error {
	var q apppb.TerminalOpen
	if proto.Unmarshal(payload, &q) != nil {
		return invalid("invalid terminal request")
	}
	if !validID(q.GetSession()) {
		return invalid("invalid terminal session")
	}
	if (q.Terminal != "" || q.Start) && !validID(q.Terminal) {
		return invalid("invalid terminal ID")
	}
	opts := TerminalOpenOptions{
		Cols:    int(q.Cols),
		Rows:    int(q.Rows),
		Observe: q.Observe,
		History: int(q.History),
		Resumed: q.Resumed,
		Display: terminalDisplayFromProto(q.GetDisplay()),
	}
	if err := ValidateTerminalOpenOptions(opts); err != nil {
		return err
	}
	if a.terminals.viewers.Add(1) > MaxTerminalViewers {
		a.terminals.viewers.Add(-1)
		return &state.Rejection{Code: "busy", Message: "too many terminal viewers"}
	}
	defer a.terminals.viewers.Add(-1)
	if q.Native {
		if q.Terminal != "" || q.Start {
			return invalid("invalid native terminal request")
		}
		return a.openAgentTerminal(ctx, q.Session, opts, ch)
	}
	if q.Observe {
		return invalid("observe mode is only supported for live plugin terminals")
	}
	var name string
	if q.GetStart() {
		var err error
		name, err = terminalShell(ctx)
		if err != nil {
			return err
		}
	}
	var s *shell
	err := a.srv.Update(ctx, func(tx state.Tx) error {
		session, err := loadSession(tx, q.GetSession())
		if err != nil {
			return err
		}
		if session.GetUnlisted() {
			return invalid("session is archived")
		}
		s, err = a.terminals.open(terminalKey{session.GetId(), q.Terminal}, session.GetCwd(), name)
		return err
	})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	received := make(chan error, 1)
	go func() { received <- s.receiveWithStage(ctx, ch, a.stageTerminalPut) }()
	var at int64 = -1
	list, listChanged := a.terminals.list(q.Session)
	for {
		msg := &apppb.TerminalScreen{}
		var changed <-chan struct{}
		if s != nil {
			msg, at, changed = s.screen(at)
			msg.Terminal = s.id
			if !msg.Running {
				changed = nil
			}
		}
		msg.Terminals = list
		list = nil
		if err := sendScreen(ctx, ch, msg); err != nil {
			return err
		}
		select {
		case err := <-received:
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		case <-ctx.Done():
			return ctx.Err()
		case <-listChanged:
			list, listChanged = a.terminals.list(q.Session)
		case <-changed:
		}
	}
}

func sendScreen(ctx context.Context, ch state.Channel, msg *apppb.TerminalScreen) error {
	b, err := proto.Marshal(msg)
	if err != nil {
		return err
	}
	return ch.Send(ctx, b)
}

func (s *shell) receive(ctx context.Context, ch state.Channel) error {
	return s.receiveWithStage(ctx, ch, nil)
}

func (s *shell) receiveWithStage(ctx context.Context, ch state.Channel, stage func(blob, name string) (File, error)) error {
	return receiveTerminal(ctx, ch, func(in *apppb.TerminalInput) error {
		if s == nil {
			return invalid("no terminal selected")
		}
		switch act := in.GetAction().(type) {
		case *apppb.TerminalInput_Data:
			select {
			case s.input <- act.Data:
			case <-ctx.Done():
				return ctx.Err()
			case <-s.done:
			}
		case *apppb.TerminalInput_Automatic:
			select {
			case s.input <- act.Automatic:
			case <-ctx.Done():
				return ctx.Err()
			case <-s.done:
			}
		case *apppb.TerminalInput_Size:
			cols, rows := act.Size.GetCols(), act.Size.GetRows()

			if err := s.pty.Resize(int(cols), int(rows)); err != nil {
				return err
			}
		case *apppb.TerminalInput_Put:
			if stage == nil {
				return &state.Rejection{Code: "unavailable", Message: "this Node keeps no files"}
			}
			file, err := stage(act.Put.GetBlob(), act.Put.GetName())
			if err != nil {
				return err
			}
			select {
			case s.input <- []byte(shellQuoteTerminalPath(file.Path)):
			case <-ctx.Done():
				return ctx.Err()
			case <-s.done:
			}
		case *apppb.TerminalInput_Stop:
			s.stop()
		}
		return nil
	})
}

func receiveTerminal(ctx context.Context, ch state.Channel, handle func(*apppb.TerminalInput) error) error {
	for {
		b, err := ch.Recv(ctx)
		if err != nil {
			return err
		}
		var in apppb.TerminalInput
		if len(b) > MaxTerminalInput+terminalInputWireSlack || proto.Unmarshal(b, &in) != nil {
			return invalid("invalid terminal input")
		}
		switch act := in.Action.(type) {
		case *apppb.TerminalInput_Data:
			if len(act.Data) > MaxTerminalInput {
				return invalid("terminal input too large")
			}
		case *apppb.TerminalInput_Automatic:
			if len(act.Automatic) > MaxTerminalInput {
				return invalid("terminal input too large")
			}
		case *apppb.TerminalInput_Size:
			cols, rows := act.Size.GetCols(), act.Size.GetRows()
			if cols < 1 || rows < 1 || cols > MaxTerminalDimension || rows > MaxTerminalDimension {
				return invalid("invalid terminal size")
			}
		case *apppb.TerminalInput_Facts:
			if err := ValidateTerminalFacts(terminalFactsFromProto(act.Facts)); err != nil {
				return err
			}
		case *apppb.TerminalInput_Put:
			id, ok := strings.CutPrefix(act.Put.GetBlob(), uploadPrefix)
			if !ok || !validUpload(id) || !validFileName(act.Put.GetName()) {
				return invalid("invalid terminal file upload")
			}
		case *apppb.TerminalInput_Stop, *apppb.TerminalInput_Release, *apppb.TerminalInput_Focus:
		default:
			return invalid("unknown terminal input")
		}
		if err := handle(&in); err != nil {
			return err
		}
	}
}

func terminalDisplayFromProto(d *apppb.TerminalDisplay) TerminalDisplay {
	if d == nil {
		return TerminalDisplay{}
	}
	return TerminalDisplay{
		FG:         d.GetFg(),
		BG:         d.GetBg(),
		Cursor:     d.GetCursor(),
		CellWidth:  int(d.GetCellWidth()),
		CellHeight: int(d.GetCellHeight()),
	}
}

func terminalFactsFromProto(f *apppb.TerminalFacts) TerminalFacts {
	if f == nil {
		return TerminalFacts{}
	}
	return TerminalFacts{
		Display: terminalDisplayFromProto(f.GetDisplay()),
		Cols:    int(f.GetCols()),
		Rows:    int(f.GetRows()),
	}
}

func terminalForbidden() error {
	return &state.Rejection{Code: "forbidden", Message: "only a permanent device can use the terminal"}
}
