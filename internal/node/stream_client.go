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
)

func Stream(ctx context.Context, dir, name string, request []byte, input io.Reader, output io.Writer) error {
	if len(request) == 0 {
		request = []byte("{}")
	}
	var compact bytes.Buffer
	if !validCallName(name) || len(request) > maxCallBody || json.Compact(&compact, request) != nil || compact.Bytes()[0] != '{' {
		return errors.New("invalid channel request")
	}
	conn, err := dialControl(dir)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if err := conn.SetWriteDeadline(time.Now().Add(controlTimeout)); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(conn, "stream %s %s\n", name, compact.Bytes()); err != nil {
		return err
	}
	writeErr := make(chan error, 1)
	if closer, ok := input.(io.Closer); ok {
		defer func() { _ = closer.Close() }()
	}
	go func() {
		if err := sendFrames(conn, input); err != nil {
			writeErr <- err
			_ = conn.Close()
		}
	}()
	lines := bufio.NewScanner(conn)
	lines.Buffer(nil, maxCallAnswer)
	for lines.Scan() {
		line := lines.Text()
		if line == "end" {
			return nil
		}
		if message, ok := strings.CutPrefix(line, "error: "); ok {
			return errors.New(message)
		}
		if !json.Valid(lines.Bytes()) {
			return errors.New("invalid stream output")
		}
		if _, err := fmt.Fprintln(output, line); err != nil {
			return err
		}
	}
	select {
	case err := <-writeErr:
		return err
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	if err := lines.Err(); err != nil {
		return err
	}
	return io.ErrUnexpectedEOF
}

func sendFrames(conn net.Conn, input io.Reader) error {
	reader := bufio.NewScanner(input)
	reader.Buffer(nil, maxCallBody+1)
	for reader.Scan() {
		if !json.Valid(reader.Bytes()) {
			return errors.New("expected one JSON value per input frame")
		}
		if err := conn.SetWriteDeadline(time.Now().Add(callTimeout)); err != nil {
			return err
		}
		if _, err := fmt.Fprintln(conn, reader.Text()); err != nil {
			return err
		}
	}
	if err := reader.Err(); err != nil {
		return err
	}
	if err := conn.SetWriteDeadline(time.Now().Add(callTimeout)); err != nil {
		return err
	}
	_, err := fmt.Fprintln(conn, "end")
	return err
}
