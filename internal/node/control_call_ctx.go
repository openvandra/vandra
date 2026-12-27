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
	"time"

	"github.com/openvandra/vandra/internal/app"
)

// ErrUncertain marks a call failure after the request was written to the
// control socket (timeout or disconnect before an answer arrived). The
// Node may have executed the command; callers must not auto-resend
// without reusing the same op.
var ErrUncertain = errors.New("command outcome uncertain")

// CallOpContext is CallOp with context cancellation and timeout, and
// distinguishes pre-send failures (such as a missing Node) from post-send
// transport failures wrapped with ErrUncertain.
func CallOpContext(ctx context.Context, dir, name, op string, request []byte) ([]byte, error) {
	if !validCallName(name) || len(request) > maxCallBody {
		return nil, errors.New("invalid method name or request too large")
	}
	if op != "" && !app.ValidOp(op) {
		return nil, errors.New("an op is 1 to 64 letters, digits, '.', '-' or '_'")
	}
	if request == nil {
		request = []byte("{}")
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, request); err != nil || compact.Bytes()[0] != '{' {
		return nil, errors.New("expected a JSON object")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	line := "call " + name
	if op != "" {
		line += " " + op
	}
	line += " " + compact.String()
	if len(line)+1 > maxCallLine || strings.ContainsAny(line, "\r\n") {
		return nil, errors.New("invalid control request: too long or contains a newline")
	}
	c, err := dialControl(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = c.Close() }()
	return callOpConn(ctx, c, line)
}

func callOpConn(ctx context.Context, c net.Conn, line string) ([]byte, error) {
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	deadline := time.Now().Add(callTimeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	if err := c.SetDeadline(deadline); err != nil {
		return nil, err
	}
	if _, err := fmt.Fprintln(c, line); err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("%w: %w", ErrUncertain, ctx.Err())
		}
		return nil, fmt.Errorf("%w: %w", ErrUncertain, err)
	}
	answer, err := bufio.NewReader(io.LimitReader(c, int64(maxCallAnswer))).ReadString('\n')
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("%w: %w", ErrUncertain, ctx.Err())
		}
		return nil, fmt.Errorf("%w: %w", ErrUncertain, err)
	}
	answer = strings.TrimSpace(answer)
	if msg, ok := strings.CutPrefix(answer, "error: "); ok {
		if msg == "timeout" || strings.HasPrefix(msg, "timeout:") {
			return nil, fmt.Errorf("%w: %s", ErrUncertain, msg)
		}
		return nil, errors.New(msg)
	}
	return []byte(answer), nil
}
