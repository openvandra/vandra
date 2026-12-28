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
	"sync"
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

// beforeStaleControlRemove is a test hook called after confirming a stale
// control socket is dead and before unlinking it, while the directory lock is held.
var beforeStaleControlRemove func()

// dialControlSocket probes an existing control socket; overridden only in tests.
var dialControlSocket = func(path string, timeout time.Duration) (net.Conn, error) {
	return net.DialTimeout("unix", path, timeout)
}

func listenControl(dir string) (net.Listener, error) {
	path := filepath.Join(dir, controlName)
	if len(path) > maxSocketPath {
		return nil, fmt.Errorf("node: %s is too long a path for the control socket: use a directory under %d bytes", path, maxSocketPath-len(controlName)-1)
	}
	lock, err := lockDir(dir)
	if err != nil {
		return nil, err
	}
	ln, err := listenControlLocked(lock)
	if err != nil {
		_ = lock.Close()
		return nil, err
	}
	attachControlLock(ln, lock, true)
	return ln, nil
}

func listenControlLocked(lock *dirLock) (net.Listener, error) {
	if lock == nil {
		return nil, errors.New("node: directory lock required before listening on control socket")
	}
	dir := lock.Dir()
	path := filepath.Join(dir, controlName)
	if len(path) > maxSocketPath {
		return nil, fmt.Errorf("node: %s is too long a path for the control socket: use a directory under %d bytes", path, maxSocketPath-len(controlName)-1)
	}
	if err := lock.verify(); err != nil {
		return nil, err
	}
	if info, err := os.Lstat(path); err == nil {
		if err := checkControlPeer(path); err != nil {
			return nil, err
		}
		// An older build without owner.lock may still be serving this directory.
		// Only unlink when the dial definitively reports no listener (ECONNREFUSED
		// or ENOENT); timeouts and uncertain errors preserve the socket and refuse.
		if c, err := dialControlSocket(path, time.Second); err == nil {
			_ = c.Close()
			return nil, fmt.Errorf("%w in %s: stop the older process before starting", ErrLegacyOwner, dir)
		} else if !isDeadSocketErr(err) {
			return nil, fmt.Errorf("%w in %s: could not confirm existing control socket is inactive (%w)", ErrLegacyOwner, dir, err)
		}
		// Re-verify the path still points to the locked directory after probing
		// so a symlink change during dial cannot unlink or publish elsewhere.
		if err := lock.verify(); err != nil {
			return nil, err
		}
		if beforeStaleControlRemove != nil {
			beforeStaleControlRemove()
		}
		if err := removeSameFile(path, info); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err := lock.verify(); err != nil {
		return nil, err
	}
	ln, err := bindControl(path)
	if err != nil {
		return nil, err
	}
	attachControlLock(ln, lock, false)
	return ln, nil
}

func checkLegacyControlOwner(lock *dirLock) error {
	if err := lock.verify(); err != nil {
		return err
	}
	dir := lock.Dir()
	path := filepath.Join(dir, controlName)
	if _, err := os.Lstat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if err := checkControlPeer(path); err != nil {
		return err
	}
	if c, err := dialControlSocket(path, time.Second); err == nil {
		_ = c.Close()
		return fmt.Errorf("%w in %s: stop the older process before continuing", ErrLegacyOwner, dir)
	} else if !isDeadSocketErr(err) {
		return fmt.Errorf("%w in %s: could not confirm existing control socket is inactive (%w)", ErrLegacyOwner, dir, err)
	}
	return lock.verify()
}

func attachControlLock(ln net.Listener, lock *dirLock, owns bool) {
	if cl, ok := ln.(*controlListener); ok {
		cl.lock = lock
		cl.ownsLock = owns
	}
}

func controlListenerDir(ln net.Listener) (string, error) {
	cl, ok := ln.(*controlListener)
	if !ok {
		return "", errors.New("endpoints directory unavailable")
	}
	if err := cl.lock.verify(); err != nil {
		return "", err
	}
	return filepath.Dir(cl.path), nil
}

// serveControl answers requests from local commands until ln closes.
func serveControl(ctx context.Context, ln net.Listener, pair func() string, appKey func() (string, error), devs *devices, waiting *pairings, owners *nodeOwners, log *slog.Logger, endpointsChanged func(), control func(context.Context, string) (string, error), local *localAPI) {
	serveControlWithHealth(ctx, ln, pair, appKey, devs, waiting, owners, log, endpointsChanged, control, local, nil)
}

func serveControlWithHealth(ctx context.Context, ln net.Listener, pair func() string, appKey func() (string, error), devs *devices, waiting *pairings, owners *nodeOwners, log *slog.Logger, endpointsChanged func(), control func(context.Context, string) (string, error), local *localAPI, health func() HealthInfo) {
	serveControlWithProbes(ctx, ln, pair, appKey, devs, waiting, owners, log, endpointsChanged, control, local, health, nil)
}

func serveControlWithProbes(ctx context.Context, ln net.Listener, pair func() string, appKey func() (string, error), devs *devices, waiting *pairings, owners *nodeOwners, log *slog.Logger, endpointsChanged func(), control func(context.Context, string) (string, error), local *localAPI, health func() HealthInfo, activity func(context.Context) ActivityInfo) {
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
			limit := &io.LimitedReader{R: c, N: int64(maxCallLine)}
			reader := bufio.NewReader(limit)
			stopRead := context.AfterFunc(ctx, func() { _ = c.SetReadDeadline(time.Now()) })
			line, err := reader.ReadString('\n')
			stopRead()
			if err != nil || ctx.Err() != nil || len(line) > maxControlLine && !strings.HasPrefix(line, "call ") && !strings.HasPrefix(line, "stream ") {
				return
			}
			request := strings.TrimSpace(line)
			timeout := requestTimeout(request)
			_ = c.SetDeadline(time.Now().Add(timeout))
			switch {
			case strings.HasPrefix(request, "stream ") && local != nil:
				limit.N = 1<<63 - 1
				serveStream(ctx, c, reader, strings.TrimPrefix(request, "stream "), local.stream)
			case strings.HasPrefix(request, "upload ") && local != nil && local.upload != nil:
				limit.N = 1<<63 - 1
				serveLocalUpload(ctx, c, reader, strings.TrimPrefix(request, "upload "), local.upload)
			case strings.HasPrefix(request, "call ") && local != nil:
				serveLocalCall(ctx, c, strings.TrimPrefix(request, "call "), local.call)
			case request == "health" && health != nil:
				b, err := json.Marshal(health())
				if err != nil {
					_, _ = fmt.Fprintln(c, "error: "+err.Error())
					return
				}
				_, _ = fmt.Fprintln(c, string(b))
			case request == "activity" && activity != nil:
				callCtx, done := context.WithTimeout(ctx, timeout)
				info := activity(callCtx)
				done()
				b, err := json.Marshal(info)
				if err != nil {
					_, _ = fmt.Fprintln(c, "error: "+err.Error())
					return
				}
				_, _ = fmt.Fprintln(c, string(b))
			case request == "endpoints changed" && endpointsChanged != nil:
				endpointsChanged()
				_, _ = fmt.Fprintln(c, "ok")
			case (strings.HasPrefix(request, "endpoints add ") || strings.HasPrefix(request, "endpoints remove ")) && endpointsChanged != nil:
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
	c, err := dialControl(dir)
	if err != nil {
		return "", err
	}
	defer func() { _ = c.Close() }()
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

func dialControl(dir string) (net.Conn, error) {
	if err := checkControlDir(dir); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, controlName)
	if err := checkControlPeer(path); err != nil {
		return nil, err
	}
	conn, err := net.DialTimeout("unix", path, controlTimeout)
	if err != nil {
		return nil, fmt.Errorf("no Node is running in %s: %w", dir, err)
	}
	if err := checkControlUID(conn, os.Geteuid()); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}
