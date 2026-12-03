package app

import (
	"context"
	"errors"
	"io"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func (a *App) viewTerminal(ctx context.Context, peer keywire.Peer, payload []byte, ch state.Channel) error {
	if !device(peer) || a.Devices == nil {
		return terminalForbidden()
	}
	member, temporary := a.Devices.Standing(peer.Key.String())
	if !member || temporary {
		return terminalForbidden()
	}
	var q apppb.TerminalOpen
	if proto.Unmarshal(payload, &q) != nil || !validID(q.GetSession()) {
		return invalid("invalid terminal session")
	}
	if (q.Terminal != "" || q.Start) && !validID(q.Terminal) {
		return invalid("invalid terminal ID")
	}
	if a.terminals.viewers.Add(1) > 32 {
		a.terminals.viewers.Add(-1)
		return &state.Rejection{Code: "busy", Message: "too many terminal viewers"}
	}
	defer a.terminals.viewers.Add(-1)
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
	go func() { received <- s.receive(ctx, ch) }()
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
	for {
		b, err := ch.Recv(ctx)
		if err != nil {
			return err
		}
		if s == nil {
			return invalid("no terminal selected")
		}
		var in apppb.TerminalInput
		if len(b) > (16<<10)+8 || proto.Unmarshal(b, &in) != nil {
			return invalid("invalid terminal input")
		}
		switch act := in.GetAction().(type) {
		case *apppb.TerminalInput_Data:
			if len(act.Data) > 16<<10 {
				return invalid("terminal input too large")
			}
			select {
			case s.input <- act.Data:
			case <-ctx.Done():
				return ctx.Err()
			case <-s.done:
				continue
			}
		case *apppb.TerminalInput_Size:
			cols, rows := act.Size.GetCols(), act.Size.GetRows()
			if cols < 1 || rows < 1 || cols > 1000 || rows > 1000 {
				return invalid("invalid terminal size")
			}
			if err := s.pty.Resize(int(cols), int(rows)); err != nil {
				return err
			}
		case *apppb.TerminalInput_Stop:
			s.stop()
		default:
			return invalid("unknown terminal input")
		}
	}
}

func terminalForbidden() error {
	return &state.Rejection{Code: "forbidden", Message: "only a permanent device can use the terminal"}
}
