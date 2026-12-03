package node

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"

	"github.com/Bowl42/vandra/internal/exit"
)

func serveExitControl(ctx context.Context, ln net.Listener, host *exit.Host, status func(context.Context) (string, error), endpointsChanged func()) {
	busy := make(chan struct{}, maxControlConns)
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		select {
		case busy <- struct{}{}:
		default:
			_ = c.Close()
			continue
		}
		go func() {
			defer func() { <-busy }()
			defer func() { _ = c.Close() }()
			_ = c.SetDeadline(time.Now().Add(controlTimeout))
			line, err := bufio.NewReader(io.LimitReader(c, maxControlLine)).ReadString('\n')
			if err != nil {
				return
			}
			if strings.TrimSpace(line) == "endpoints changed" {
				endpointsChanged()
				_, _ = fmt.Fprintln(c, "ok")
				return
			}
			var q ExitRequest
			if json.Unmarshal([]byte(line), &q) != nil {
				_, _ = fmt.Fprintln(c, "error: invalid Exit command")
				return
			}
			callCtx, done := context.WithTimeout(ctx, controlTimeout)
			defer done()
			var answer string
			switch q.Command {
			case "offer":
				answer, err = host.Offer(callCtx, q.Label, q.Entries, q.Days)
			case "grants":
				var b []byte
				b, err = json.Marshal(host.Grants())
				answer = string(b)
			case "revoke":
				err = host.Revoke(q.Label)
				answer = "revoked"
			case "status":
				answer, err = status(callCtx)
			default:
				err = errors.New("unknown Exit command")
			}
			if err != nil {
				_, _ = fmt.Fprintln(c, "error: "+err.Error())
				return
			}
			if strings.ContainsAny(answer, "\r\n") {
				_, _ = fmt.Fprintln(c, "error: invalid command answer")
				return
			}
			_, _ = fmt.Fprintln(c, answer)
		}()
	}
}

// AskExit permits the bounded grant listing, which can exceed a Node's roster.
func AskExit(dir, request string) (string, error) { return ask(dir, request, 4<<20) }
