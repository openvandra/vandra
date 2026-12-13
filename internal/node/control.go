package node

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// The control socket lets commands run by the Node's user, such as
// "vandra pair", ask the running Node for things. It sits in the Node's
// directory, which only that user can enter.
const (
	controlName    = "control.sock"
	controlTimeout = 5 * time.Second
	// Adding an Exit dials its lender twice, for up to 20 seconds each,
	// and asks what it lends.
	exitAddTimeout = time.Minute
	// A request adding an Exit carries its offer code, of up to 32 KiB,
	// and its dial addresses; one adding a provider, its key of up to 8 KiB.
	maxControlLine = 40 << 10
	// A full list includes names escaped by JSON and three timestamps per member.
	maxControlAnswer = 256 << 10
	maxControlConns  = 8
	// maxSocketPath fits macOS (104 bytes) and Windows/Linux (108),
	// leaving room for the terminating NUL.
	maxSocketPath = 103
)

func listenControl(dir string) (net.Listener, error) {
	path := filepath.Join(dir, controlName)
	if len(path) > maxSocketPath {
		return nil, fmt.Errorf("node: %s is too long a path for the control socket: use a directory under %d bytes", path, maxSocketPath-len(controlName)-1)
	}
	if err := secureControlDir(dir); err != nil {
		return nil, err
	}
	if _, err := os.Lstat(path); err == nil {
		if err := checkControlPeer(path); err != nil {
			return nil, err
		}
	}
	// A socket left by a Node that did not stop cleanly; one still serving
	// answers, and is not taken over.
	if c, err := net.DialTimeout("unix", path, time.Second); err == nil {
		_ = c.Close()
		return nil, errors.New("node: another Node is running in " + dir)
	}
	_ = os.Remove(path)
	return bindControl(path)
}

// serveControl answers requests from local commands until ln closes.
func serveControl(ctx context.Context, ln net.Listener, pair func() string, appKey func() (string, error), devs *devices, waiting *pairings, owners *nodeOwners, log *slog.Logger, endpointsChanged func(), control func(context.Context, string) (string, error), localCall func(context.Context, string, []byte) ([]byte, error)) {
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
			line, err := bufio.NewReader(io.LimitReader(c, int64(maxCallLine))).ReadString('\n')
			if err != nil || ctx.Err() != nil || len(line) > maxControlLine && !strings.HasPrefix(line, "call ") {
				return
			}
			request := strings.TrimSpace(line)
			timeout := requestTimeout(request)
			_ = c.SetDeadline(time.Now().Add(timeout))
			switch {
			case strings.HasPrefix(request, "call ") && localCall != nil:
				serveLocalCall(ctx, c, strings.TrimPrefix(request, "call "), localCall)
			case request == "endpoints changed" && endpointsChanged != nil:
				endpointsChanged()
				_, _ = fmt.Fprintln(c, "ok")
			case request == "app key":
				answer, err := appKey()
				if err != nil {
					_, _ = fmt.Fprintln(c, "error: "+err.Error())
					return
				}
				_, _ = fmt.Fprintln(c, answer)
			case request == "pair":
				log.Info("invite made for pairing")
				_, _ = fmt.Fprintln(c, pair())
			case strings.HasPrefix(request, "pairing "):
				answer, err := answerPairing(waiting, strings.TrimSuffix(line, "\n"))
				if err != nil {
					_, _ = fmt.Fprintln(c, "error: "+err.Error())
					return
				}
				_, _ = fmt.Fprintln(c, answer)
			case strings.HasPrefix(request, "update "):
				callCtx, done := context.WithTimeout(ctx, timeout-time.Second)
				answer, err := owners.update(callCtx, request)
				done()
				if err != nil {
					_, _ = fmt.Fprintln(c, "error: "+err.Error())
					return
				}
				_, _ = fmt.Fprintln(c, answer)
			case request == "nodes" || strings.HasPrefix(request, "nodes remove "):
				answer, err := answerNodes(owners, request)
				if err != nil {
					_, _ = fmt.Fprintln(c, "error: "+err.Error())
					return
				}
				_, _ = fmt.Fprintln(c, answer)
			case (request == "bridges" || strings.HasPrefix(request, "bridges ") || request == "providers" || strings.HasPrefix(request, "providers ") || request == "relays" || strings.HasPrefix(request, "relays ") || request == "exits" || strings.HasPrefix(request, "exits ")) && control != nil:
				callCtx, done := context.WithTimeout(ctx, timeout)
				answer, err := control(callCtx, request)
				done()
				if err != nil {
					_, _ = fmt.Fprintln(c, "error: "+err.Error())
					return
				}
				_, _ = fmt.Fprintln(c, answer)
			case request == "netcheck":
				b, _ := json.Marshal(owners.network.NetCheck(ctx))
				_, _ = fmt.Fprintln(c, string(b))
			case request == "devices":
				b, _ := json.Marshal(devs.list())
				_, _ = fmt.Fprintln(c, string(b))
			case strings.HasPrefix(request, "revoke-plugin "):
				count, err := devs.revokePlugin(strings.TrimPrefix(request, "revoke-plugin "))
				if err != nil {
					_, _ = fmt.Fprintln(c, "error: "+err.Error())
					return
				}
				_, _ = fmt.Fprintf(c, "revoked %d devices\n", count)
			case strings.HasPrefix(request, "revoke "):
				key, err := devs.revoke(strings.TrimPrefix(request, "revoke "))
				if err != nil {
					_, _ = fmt.Fprintln(c, "error: "+err.Error())
					return
				}
				_, _ = fmt.Fprintf(c, "revoked %.12s\n", key)
			default:
				_, _ = fmt.Fprintln(c, "error: unknown request")
			}
		}()
	}
}

func requestTimeout(request string) time.Duration {
	if strings.HasPrefix(request, "call ") {
		return callTimeout
	}
	if strings.HasPrefix(request, "update ") {
		return updateCheckTimeout + 2*controlTimeout
	}
	if strings.HasPrefix(request, "exits add ") {
		return exitAddTimeout
	}
	return controlTimeout
}

// Ask sends a request to the Node running in dir and returns its answer.
func Ask(dir, request string) (string, error) {
	limit := maxControlLine
	if strings.HasPrefix(request, "call ") {
		limit = maxCallLine
	}
	return ask(dir, request, limit, maxControlAnswer)
}

func ask(dir, request string, maxRequest, maxAnswer int) (string, error) {
	if len(request)+1 > maxRequest || strings.ContainsAny(request, "\r\n") {
		return "", errors.New("invalid control request: too long or contains a newline")
	}
	if err := checkControlDir(dir); err != nil {
		return "", err
	}
	path := filepath.Join(dir, controlName)
	if err := checkControlPeer(path); err != nil {
		return "", err
	}
	c, err := net.DialTimeout("unix", path, controlTimeout)
	if err != nil {
		return "", fmt.Errorf("no Node is running in %s: %w", dir, err)
	}
	defer func() { _ = c.Close() }()
	if err := checkControlUID(c, os.Geteuid()); err != nil {
		return "", err
	}
	_ = c.SetDeadline(time.Now().Add(requestTimeout(request)))
	if _, err := fmt.Fprintln(c, request); err != nil {
		return "", err
	}
	answer, err := bufio.NewReader(io.LimitReader(c, int64(maxAnswer))).ReadString('\n')
	if err != nil {
		return "", err
	}
	answer = strings.TrimSpace(answer)
	if msg, ok := strings.CutPrefix(answer, "error: "); ok {
		return "", errors.New(msg)
	}
	return answer, nil
}
