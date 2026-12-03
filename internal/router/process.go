package router

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"slices"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

const callTimeout = 3 * time.Second

var errRefused = errors.New("router: request refused")

// process is one stdio connection. A broken protocol or timeout stops it;
// Plugin owns its replacement and backoff.
type process struct {
	stopped  atomic.Bool
	identity RouterInfo
	cmd      *exec.Cmd
	in       io.WriteCloser
	scan     *bufio.Scanner
	busy     chan struct{}
	once     sync.Once
	next     uint64
}

func startProcess(ctx context.Context, id string, argv []string, env []string) (*process, error) {
	if !ValidID(id) {
		return nil, errors.New("router: invalid plugin id")
	}
	if len(argv) == 0 {
		return nil, errors.New("router: missing command")
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Env = env

	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		_ = in.Close()
		return nil, err
	}
	p := &process{cmd: cmd, in: in, scan: bufio.NewScanner(out), busy: make(chan struct{}, 1)}
	p.scan.Buffer(make([]byte, 1024), maxLine)
	if err := cmd.Start(); err != nil {
		_ = in.Close()
		_ = out.Close()
		return nil, err
	}
	go func() { _ = cmd.Wait(); p.stopped.Store(true) }()
	if err := p.call(ctx, "initialize", struct{}{}, &p.identity); err != nil {
		p.Close()
		return nil, err
	}
	if p.identity.ID != id || p.identity.Name == "" || len(p.identity.Name) > 128 || !utf8.ValidString(p.identity.Name) || (len(p.identity.Capabilities) != 0 && !slices.Equal(p.identity.Capabilities, []string{"content"})) {
		p.Close()
		return nil, errors.New("router: unexpected identity or capabilities")
	}

	return p, nil
}

// ValidID checks a configured router identifier.
func ValidID(id string) bool {
	if len(id) == 0 || len(id) > 64 {
		return false
	}
	for _, c := range id {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return false
		}
	}
	return true
}

func (p *process) ID() string { return p.identity.ID }
func (p *process) Close() {
	p.once.Do(func() { p.stopped.Store(true); _ = p.in.Close(); _ = p.cmd.Process.Kill() })
}

func (p *process) call(ctx context.Context, method string, params, result any) error {
	select {
	case p.busy <- struct{}{}:
	default:
		return errors.New("router: busy")
	}
	defer func() { <-p.busy }()
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	p.next++
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	b, err := json.Marshal(message{JSONRPC: "2.0", ID: p.next, Method: method, Params: raw})
	if err != nil {
		return err
	}
	if len(b) >= maxLine {
		return errors.New("router: request too large")
	}
	done := make(chan struct{})
	var callErr error
	go func() {
		defer close(done)
		callErr = func() error {
			if _, err := p.in.Write(append(b, '\n')); err != nil {
				return err
			}
			if !p.scan.Scan() {
				return errors.New("router: plugin stopped or oversized reply")
			}
			var reply message
			if err := json.Unmarshal(p.scan.Bytes(), &reply); err != nil || reply.JSONRPC != "2.0" || reply.ID != p.next || reply.Method != "" || (reply.Error == nil) == (len(reply.Result) == 0) {
				return errors.New("router: malformed reply")
			}
			if reply.Error != nil {
				return errRefused
			}
			if string(reply.Result) == "null" {
				return errors.New("router: missing result")
			}
			return json.Unmarshal(reply.Result, result)
		}()
	}()
	select {
	case <-done:
		if callErr != nil && !errors.Is(callErr, errRefused) {
			p.Close()
		}
		return callErr
	case <-ctx.Done():
		p.Close()
		<-done
		return ctx.Err()
	}

}

func (p *process) Route(ctx context.Context, request RouteRequest) (RouteDecision, error) {
	if !slices.Contains(p.identity.Capabilities, "content") {
		request.Content = nil
	}
	var decision RouteDecision
	if err := p.call(ctx, "route", request, &decision); err != nil {
		return RouteDecision{}, err
	}
	if err := ValidateDecision(request, decision); err != nil {
		p.Close()
		return RouteDecision{}, err
	}
	return decision, nil
}
