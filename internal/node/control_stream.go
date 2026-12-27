package node

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app"
)

type streamHandler func(context.Context, string, []byte, state.Channel) error

type localAPI struct {
	call   func(context.Context, string, []byte) ([]byte, error)
	stream streamHandler
	upload uploadHandler
}

type socketStream struct {
	conn   net.Conn
	input  chan []byte
	mu     sync.Mutex
	closed bool
}

func (stream *socketStream) Send(ctx context.Context, data []byte) error {
	stream.mu.Lock()
	defer stream.mu.Unlock()
	if stream.closed {
		return io.ErrClosedPipe
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(data) >= maxCallAnswer || bytes.ContainsAny(data, "\r\n") || !json.Valid(data) {
		return errors.New("invalid or oversized stream output")
	}
	deadline := time.Now().Add(callTimeout)
	if end, ok := ctx.Deadline(); ok && end.Before(deadline) {
		deadline = end
	}
	if err := stream.conn.SetWriteDeadline(deadline); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { _ = stream.conn.Close() })
	defer stop()
	_, err := fmt.Fprintf(stream.conn, "%s\n", data)
	return err
}

func (stream *socketStream) Recv(ctx context.Context) ([]byte, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case data, ok := <-stream.input:
		if !ok {
			return nil, io.EOF
		}
		return data, nil
	}
}

func (stream *socketStream) Close() error {
	stream.mu.Lock()
	defer stream.mu.Unlock()
	stream.closed = true
	return nil
}

func (stream *socketStream) receive(ctx context.Context, reader io.Reader, outputOnly bool) {
	lines := bufio.NewScanner(reader)
	lines.Buffer(nil, maxCallBody+1)
	ended := false
	for lines.Scan() {
		if ended {
			return
		}
		if lines.Text() == "end" {
			close(stream.input)
			ended = true
			continue
		}
		if outputOnly || !json.Valid(lines.Bytes()) {
			return
		}
		// A stalled consumer must not keep the only socket reader from EOF.
		timer := time.NewTimer(250 * time.Millisecond)
		select {
		case stream.input <- []byte(lines.Text()):
			timer.Stop()
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
			return
		}
	}
}

func serveStream(parent context.Context, conn net.Conn, reader io.Reader, opening string, handle streamHandler) {
	name, body, ok := strings.Cut(opening, " ")
	if !ok || !validCallName(name) || len(body) > maxCallBody || !strings.HasPrefix(body, "{") || !json.Valid([]byte(body)) {
		_, _ = fmt.Fprintln(conn, "error: invalid stream request")
		return
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	_ = conn.SetDeadline(time.Time{})
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	stream := &socketStream{conn: conn, input: make(chan []byte, 1)}
	go func() {
		defer cancel()
		stream.receive(ctx, reader, app.OutputOnlyStream(name))
	}()
	err := handle(ctx, name, []byte(body), stream)
	_ = stream.Close()
	_ = conn.SetWriteDeadline(time.Now().Add(controlTimeout))
	if err != nil {
		_, _ = fmt.Fprintln(conn, "error: "+strings.NewReplacer("\n", " ", "\r", " ").Replace(err.Error()))
		return
	}
	_, _ = fmt.Fprintln(conn, "end")
}
