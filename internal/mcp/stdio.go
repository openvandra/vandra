package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"sync"
)

const (
	// maxLine bounds one message read from a stdio client.
	maxLine = 4 << 20
	// maxStdioCalls bounds the requests under way at once on stdio.
	maxStdioCalls = 8
)

// ServeStdio serves b over in and out, one JSON message a line, as an MCP
// client starts a stdio server. b's tools are read once, at the start.
func ServeStdio(ctx context.Context, b Backend, in io.Reader, out io.Writer) error {
	tools, err := b.Tools(ctx)
	if err != nil {
		return err
	}
	b = fixedTools{b, tools}
	var writes sync.Mutex
	write := func(r response) {
		b, _ := json.Marshal(r)
		writes.Lock()
		defer writes.Unlock()
		_, _ = out.Write(append(b, '\n'))
	}
	slots := make(chan struct{}, maxStdioCalls)
	var calls sync.WaitGroup
	defer calls.Wait()
	scan := bufio.NewScanner(in)
	scan.Buffer(make([]byte, 4096), maxLine)
	for scan.Scan() {
		var m message
		if json.Unmarshal(scan.Bytes(), &m) != nil {
			write(response{JSONRPC: "2.0", Error: &rpcError{Code: codeParse, Message: "parse error"}})
			continue
		}
		if len(m.ID) == 0 {
			continue // a notification
		}
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			return ctx.Err()
		}
		calls.Add(1)
		go func() {
			defer calls.Done()
			defer func() { <-slots }()
			write(handle(ctx, b, m).res)
		}()
	}
	return scan.Err()
}

// fixedTools is a Backend whose tools were read once.
type fixedTools struct {
	Backend
	tools []Tool
}

func (f fixedTools) Tools(context.Context) ([]Tool, error) { return f.tools, nil }
