package admission

import (
	"bufio"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"slices"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

const callTimeout = 3 * time.Second

var errRefused = errors.New("admission: request refused")

// process is one stdio connection. A broken protocol or timeout stops it;
// Plugin owns its replacement and backoff.
type process struct {
	stopped  atomic.Bool
	identity Identity
	cmd      *exec.Cmd
	in       io.WriteCloser
	scan     *bufio.Scanner
	busy     chan struct{}
	once     sync.Once
	next     uint64
}

func startProcess(ctx context.Context, id string, argv []string, dir string, env []string) (*process, error) {
	if !validID(id) {
		return nil, errors.New("admission: invalid plugin id")
	}
	if len(argv) == 0 {
		return nil, errors.New("admission: missing command")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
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
	if err := p.call(ctx, "initialize", struct {
		Dir string `json:"dir"`
	}{dir}, &p.identity); err != nil {
		p.Close()
		return nil, err
	}
	if p.identity.ID != id || p.identity.Name == "" || len(p.identity.Name) > 128 || !utf8.ValidString(p.identity.Name) || (!slices.Equal(p.identity.Capabilities, []string{"knock"}) && !slices.Equal(p.identity.Capabilities, []string{"knock", "http"})) {
		p.Close()
		return nil, errors.New("admission: unexpected plugin identity or capabilities")
	}
	if _, err := DecodeSchema(p.identity.Config); err != nil {
		p.Close()
		return nil, err
	}
	return p, nil
}

func validID(id string) bool {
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
		return ErrBusy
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
		return errors.New("admission: request too large")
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
				return errors.New("admission: plugin stopped or oversized reply")
			}
			var reply message
			if err := json.Unmarshal(p.scan.Bytes(), &reply); err != nil || reply.JSONRPC != "2.0" || reply.ID != p.next || reply.Method != "" || (reply.Error == nil) == (len(reply.Result) == 0) {
				return errors.New("admission: malformed reply")
			}
			if reply.Error != nil {
				return errRefused
			}
			if string(reply.Result) == "null" {
				return errors.New("admission: missing result")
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

func (p *process) Verify(ctx context.Context, v Verification) (Decision, error) {
	key, err := hex.DecodeString(v.DevicePublicKey)
	if err != nil || len(key) != 32 || len(v.Evidence) > MaxEvidence || len(v.Origin) > 2048 {
		return Decision{}, errors.New("admission: invalid verification")
	}
	// Pointers distinguish a missing decision from a denial.
	var reply struct {
		Allow   *bool   `json:"allow"`
		Subject *string `json:"subject"`
	}
	if err := p.call(ctx, "verify", v, &reply); err != nil {
		return Decision{}, err
	}
	if reply.Allow == nil || reply.Subject == nil || len(*reply.Subject) > MaxSubject || !utf8.ValidString(*reply.Subject) {
		p.Close()
		return Decision{}, errors.New("admission: malformed decision")
	}
	return Decision{Allow: *reply.Allow, Subject: *reply.Subject}, nil
}

// PasswordStatus and SetPassword belong only to the shipped password plugin.
func (p *process) PasswordStatus(ctx context.Context) (bool, error) {
	var reply struct {
		Enabled *bool `json:"enabled"`
	}
	err := p.call(ctx, "password.status", struct{}{}, &reply)
	if err == nil && reply.Enabled == nil {
		err = errors.New("admission: malformed password status")
		p.Close()
	}
	if err != nil {
		return false, err
	}
	return *reply.Enabled, nil
}

func (p *process) SetPassword(ctx context.Context, password string) (bool, error) {
	var reply struct {
		Enabled *bool `json:"enabled"`
	}
	err := p.call(ctx, "password.set", struct {
		Password string `json:"password"`
	}{password}, &reply)
	if err == nil && reply.Enabled == nil {
		err = errors.New("admission: malformed password status")
		p.Close()
	}
	if err != nil {
		return false, err
	}
	return *reply.Enabled, nil
}
