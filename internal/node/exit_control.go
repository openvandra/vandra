package node

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"google.golang.org/protobuf/proto"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/openvandra/vandra/internal/exit"
)

// Up to 34 plans with eight windows and JSON-escaped 128-byte keys.
const maxExitControlLine = 320 << 10

func serveExitControl(ctx context.Context, ln net.Listener, host *exit.Host, status func(context.Context) (string, error), reload func() error, policy func([]exit.LendingPolicy) error, endpointsChanged func(), relays func([]string) error) {
	var handlers sync.WaitGroup
	defer handlers.Wait()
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
		handlers.Add(1)
		go func() {
			defer handlers.Done()
			defer func() { <-busy }()
			defer func() { _ = c.Close() }()
			_ = c.SetDeadline(time.Now().Add(controlTimeout))
			stopRead := context.AfterFunc(ctx, func() { _ = c.SetReadDeadline(time.Now()) })
			line, err := bufio.NewReader(io.LimitReader(c, maxExitControlLine)).ReadString('\n')
			stopRead()
			if err != nil {
				return
			}
			request := strings.TrimSpace(line)
			if request == "endpoints changed" {
				endpointsChanged()
				_, _ = fmt.Fprintln(c, "ok")
				return
			}
			if strings.HasPrefix(request, "endpoints add ") || strings.HasPrefix(request, "endpoints remove ") {
				dir, err := controlListenerDir(ln)
				if err != nil {
					_, _ = fmt.Fprintln(c, "error: "+err.Error())
					return
				}
				endpoint, remove := strings.TrimPrefix(request, "endpoints add "), false
				if ep, ok := strings.CutPrefix(request, "endpoints remove "); ok {
					endpoint, remove = ep, true
				}
				if err := applyEndpointChange(dir, endpoint, remove); err != nil {
					_, _ = fmt.Fprintln(c, "error: "+err.Error())
					return
				}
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
				switch {
				case q.NoExpiry:
					answer, err = host.OfferUntil(callCtx, q.Label, q.Entries, time.Time{})
				case q.ExpiresMs != 0:
					answer, err = host.OfferUntil(callCtx, q.Label, q.Entries, time.UnixMilli(q.ExpiresMs))
				default:
					answer, err = host.Offer(callCtx, q.Label, q.Entries, q.Days)
				}
			case "expiry":
				var end time.Time
				switch {
				case q.NoExpiry:
				case q.ExpiresMs != 0:
					end = time.UnixMilli(q.ExpiresMs)
				case q.Days >= 1 && q.Days <= 366:
					end = time.Now().Add(time.Duration(q.Days) * 24 * time.Hour)
				default:
					err = errors.New("choose 1 to 366 days or no expiry")
				}
				if err == nil {
					err = host.SetExpiry(q.Label, end)
				}
				answer = "ok"
			case "grants":
				var b []byte
				b, err = json.Marshal(host.Grants())
				answer = string(b)
			case "revoke":
				err = host.Revoke(q.Label)
				answer = "revoked"
			case "active":
				answer = strconv.Itoa(host.ActiveRuns())
			case "drain":
				answer = strconv.Itoa(host.Drain())
			case "resume":
				host.Resume()
				answer = "ok"
			case "engines":
				var b []byte
				b, err = proto.Marshal(host.Server.List(callCtx))
				answer = base64.RawStdEncoding.EncodeToString(b)
			case "policy":
				if policy == nil {
					err = errors.New("lending policy unavailable")
				} else {
					err = policy(q.Policy)
				}
				answer = "ok"
			case "relays":
				if relays == nil {
					err = errors.New("only a Node's Exit follows its relays")
				} else {
					err = relays(q.Relays)
				}
				answer = "ok"
			case "name":
				err = host.SetName(q.Name)
				answer = "ok"
			case "errors":
				host.SetHideEngineErrors(q.HideEngineErrors)
				answer = "ok"
			case "reload":
				if reload != nil {
					err = reload()
				}
				answer = "ok"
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
func AskExit(dir, request string) (string, error) {
	return ask(dir, request, maxExitControlLine, 4<<20)
}
