package node

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/apppb"
	"github.com/Bowl42/vandra/internal/exit"
	"google.golang.org/protobuf/proto"
)

// hostedExit owns only a child's lifecycle and its owner-only control socket.
type hostedExit struct {
	mu        sync.Mutex
	lifecycle sync.Mutex
	configure sync.Mutex
	// policyTurn is held by one policy sync at a time. Waiting for it
	// ends with the waiter's context: a sync for a child that has stopped
	// must not wait on one asking for the next child, which is started
	// only once the first sync ends.
	policyTurn chan struct{}
	failure    string
	dir, exe   string
	env        []string
	relays     func() []string
	cancel     context.CancelFunc
	done       chan struct{}
	restart    chan struct{}
	// child stops the running child, and only it; nil between children.
	child *context.CancelFunc
	// relaysMoved says the Node's relays changed since the running child
	// last heard them; it holds one change, as the child takes the list
	// then current.
	relaysMoved chan struct{}
	providers   func(context.Context) ([]app.ExitProvider, error)
	policy      func(context.Context) []exit.LendingPolicy
	// name is the Node's current name, which the Exit lends under.
	name func() string
	// log tells why a child was restarted; nil is slog's default.
	log *slog.Logger
	// hideErrors is the lender's choice to tell borrowers a failure only
	// in the Exit's own words.
	hideErrors func() bool
}

func (h *hostedExit) SetEnabled(ctx context.Context, enabled bool) error {
	h.lifecycle.Lock()
	defer h.lifecycle.Unlock()
	h.mu.Lock()
	if enabled {
		if h.cancel == nil {
			run, cancel := context.WithCancel(app.WithoutTx(context.WithoutCancel(ctx)))
			h.cancel, h.done = cancel, make(chan struct{})
			go h.run(run, h.done)
		}
		h.mu.Unlock()
		return nil
	}
	cancel, done := h.cancel, h.done
	h.cancel, h.done = nil, nil
	if cancel != nil {
		cancel()
	}
	h.mu.Unlock()
	if done != nil {
		<-done
	}
	return nil
}

func (h *hostedExit) run(ctx context.Context, done chan struct{}) {
	defer close(done)
	for ctx.Err() == nil {
		// Each start is a child from before it reads its snapshot, so a
		// refresh failing meanwhile stops it before it can lend that.
		run, stop := context.WithCancel(ctx)
		child := &stop
		h.mu.Lock()
		h.child = child
		h.mu.Unlock()
		h.start(run, stop)
		stop()
		h.mu.Lock()
		if h.child == child {
			h.child = nil
		}
		h.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

// start runs one child until it exits or run ends.
func (h *hostedExit) start(run context.Context, stop context.CancelFunc) {
	if h.providers != nil {
		current, err := h.providers(run)
		if run.Err() != nil {
			return
		}
		if err != nil {
			current = nil
		}
		if err := h.writeProviders(current); err != nil {
			return
		}
	}
	args := []string{"exit", "--node-hosted", "--stdin-tether", "--dir", h.dir, "--listen", "127.0.0.1:0", "--lan", "--providers", filepath.Join(h.dir, "providers.json"), "--log", filepath.Join(h.dir, "exit.log")}
	for _, relay := range h.relays() {
		args = append(args, "--relay", relay)
	}
	if h.hideErrors != nil && h.hideErrors() {
		args = append(args, "--hide-engine-errors")
	}
	read, write, err := os.Pipe()
	if err != nil {
		return
	}
	defer func() { _ = write.Close() }()
	// A run already ended fails Start, and one ending after kills the child.
	cmd := exec.CommandContext(run, h.exe, args...)
	diagnostics := &exitHostErrors{}
	cmd.Stderr = diagnostics
	cmd.Env = hostedExitEnv(os.Environ(), h.env)
	cmd.Dir = h.dir
	cmd.Stdin = read
	cmd.Cancel = func() error { return write.Close() }
	cmd.WaitDelay = 5 * time.Second
	h.mu.Lock()
	h.failure = ""
	h.mu.Unlock()
	err = cmd.Start()
	_ = read.Close()
	if err != nil {
		if run.Err() == nil {
			h.mu.Lock()
			h.failure = "exit host could not start"
			h.mu.Unlock()
		}
		return
	}
	var workers sync.WaitGroup
	workers.Go(func() { _ = h.syncPolicy(run) })
	workers.Go(func() { h.followRelays(run, stop) })
	wait := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		if run.Err() == nil {
			message := diagnostics.listenerFailure()
			if message == "" {
				message = "exit host stopped before it could answer"
			}
			h.mu.Lock()
			h.failure = message
			h.mu.Unlock()
		}
		close(wait)
	}()
	select {
	case <-wait:
	case <-h.restart:
		stop()
		<-wait
	case <-run.Done():
		<-wait
	}
	stop()
	workers.Wait()
}

// relaysChanged has the running child follow the Node's relays. The
// Node calls it holding its relay settings, so the list is sent later,
// by followRelays.
func (h *hostedExit) relaysChanged() {
	select {
	case h.relaysMoved <- struct{}{}:
	default:
	}
}

// followRelays tells the child each relay change, rather than restarting
// it: a restart ends every borrower's turn and the prompt cache with it.
// A child that cannot follow is restarted, to start with the new list.
func (h *hostedExit) followRelays(ctx context.Context, restart context.CancelFunc) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-h.relaysMoved:
		}
		if _, err := h.ask(ctx, ExitRequest{Command: "relays", Relays: h.relays()}); err != nil {
			if ctx.Err() == nil {
				h.logger().Warn("restarting the Exit: it could not follow the Node's relays", "err", err)
				restart()
			}
			return
		}
	}
}

// askWait bounds how long ask waits for a child to answer, whatever the
// caller's deadline: one that never does would otherwise hold its caller,
// and the locks it holds, for good.
const askWait = time.Minute

func (h *hostedExit) ask(ctx context.Context, q ExitRequest) (string, error) {
	b, err := json.Marshal(q)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, askWait)
	defer cancel()
	h.mu.Lock()
	enabled := h.cancel != nil
	h.mu.Unlock()
	if !enabled {
		return "", errors.New("exits are off for this Node")
	}
	// Startup can include native account probes; retry only until the socket
	// starts answering, under the caller's deadline.
	for {
		h.mu.Lock()
		enabled = h.cancel != nil
		h.mu.Unlock()
		if !enabled {
			return "", errors.New("exits are off for this Node")
		}
		answer, err := AskExit(h.dir, string(b))
		if err == nil {
			return answer, nil
		}
		h.mu.Lock()
		failure := h.failure
		h.mu.Unlock()
		if failure != "" {
			return "", errors.New(failure)
		}
		// A starting child listens on its socket before it answers there:
		// a request it lets time out is asked again, but for an offer,
		// which it may have made, and for relays, which it may yet take
		// after a newer list: the child is restarted with the latest.
		retry := errors.Is(err, os.ErrNotExist) || isControlUnavailable(err) || errors.Is(err, os.ErrDeadlineExceeded) && q.Command != "offer" && q.Command != "relays"
		if !retry {
			return "", err
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func (h *hostedExit) logger() *slog.Logger {
	if h.log != nil {
		return h.log
	}
	return slog.Default()
}

func isControlUnavailable(err error) bool {
	var op *os.PathError
	return errors.As(err, &op) || errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ECONNRESET) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}

func (h *hostedExit) SyncProviders(ctx context.Context, providers []app.ExitProvider) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	// The sync is for every borrower, not just the caller: a device that
	// disconnects midway must not leave the child half synced, or have it
	// restarted as if the sync had failed.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), askWait)
	defer cancel()
	// A failed refresh must not leave a child lending stale material; the
	// next start reads a fresh snapshot. Material that cannot be read
	// makes any child's snapshot stale, the one starting included. A child
	// failing to take the refresh is the one it began with: one started
	// since has a fresher snapshot, and must not be stopped for that.
	h.mu.Lock()
	stale := h.child
	h.mu.Unlock()
	defer func() {
		if err != nil && stale != nil {
			if ctx.Err() == nil {
				h.logger().Warn("restarting the Exit: its providers could not be refreshed")
			}
			(*stale)()
		}
	}()
	if h.providers != nil {
		current, err := h.providers(ctx)
		if err != nil {
			current = nil
		}
		providers = current
	}
	if err = h.writeProviders(providers); err != nil {
		h.mu.Lock()
		stale = h.child
		h.mu.Unlock()
		return err
	}
	h.mu.Lock()
	enabled := h.cancel != nil
	h.mu.Unlock()
	if !enabled {
		return nil
	}
	if err = h.syncPolicy(ctx); err != nil {
		return err
	}
	_, err = h.ask(ctx, ExitRequest{Command: "reload"})
	return err
}

func (h *hostedExit) writeProviders(providers []app.ExitProvider) error {
	h.configure.Lock()
	defer h.configure.Unlock()
	if len(providers) > 32 {
		return errors.New("too many lent providers")
	}
	entries := slices.Clone(providers)
	keep := map[string]bool{}
	for i := range entries {
		p := &entries[i].Provider
		if p.SecretFile != "" {
			f, err := os.Open(p.SecretFile)
			if err != nil {
				return err
			}
			secret, err := io.ReadAll(io.LimitReader(f, 8193))
			_ = f.Close()
			if err != nil {
				return err
			}
			if len(secret) > 8192 {
				return errors.New("provider key is too large")
			}
			path := filepath.Join(h.dir, "keys", entries[i].Agent+"-"+p.ID)
			if err := writeFile(path, secret); err != nil {
				return err
			}
			p.SecretFile = path
			keep[filepath.Base(path)] = true
		}
	}
	b, err := json.Marshal(entries)
	if err != nil {
		return err
	}
	path := filepath.Join(h.dir, "providers.json")
	if err := writeFile(path, b); err != nil {
		return err
	}
	files, err := os.ReadDir(filepath.Join(h.dir, "keys"))
	if err != nil {
		return err
	}
	for _, file := range files {
		if !keep[file.Name()] {
			if err := os.Remove(filepath.Join(h.dir, "keys", file.Name())); err != nil {
				return err
			}
		}
	}

	return nil
}

func (h *hostedExit) Engines(ctx context.Context, p []app.ExitProvider) (*apppb.Engines, error) {
	if err := h.SyncProviders(ctx, p); err != nil {
		return nil, err
	}
	s, err := h.ask(ctx, ExitRequest{Command: "engines"})
	if err != nil {
		return nil, err
	}
	b, err := base64.RawStdEncoding.DecodeString(s)
	if err != nil {
		return nil, err
	}
	out := &apppb.Engines{}
	return out, proto.Unmarshal(b, out)
}
func (h *hostedExit) Offer(ctx context.Context, q *apppb.CreateExitOffer, p []app.ExitProvider) ([]byte, error) {
	h.mu.Lock()
	enabled := h.cancel != nil
	h.mu.Unlock()
	if !enabled {
		return nil, errors.New("exits are off for this Node")
	}
	if err := h.SyncProviders(ctx, p); err != nil {
		return nil, err
	}
	s, err := h.ask(ctx, ExitRequest{Command: "offer", Label: q.Label, Entries: q.Entries, ExpiresMs: q.ExpiresMs, NoExpiry: q.NoExpiry})
	return []byte(s), err
}
func (h *hostedExit) SetExpiry(ctx context.Context, q *apppb.SetExitGrantExpiry) error {
	_, err := h.ask(ctx, ExitRequest{Command: "expiry", Label: hex.EncodeToString(q.Id), ExpiresMs: q.ExpiresMs, NoExpiry: q.NoExpiry})
	return err
}
func (h *hostedExit) Grants(ctx context.Context) ([]*apppb.ExitGrant, error) {
	s, err := h.ask(ctx, ExitRequest{Command: "grants"})
	if err != nil {
		return nil, err
	}
	var out []*apppb.ExitGrant
	err = json.Unmarshal([]byte(s), &out)
	return out, err
}
func (h *hostedExit) Revoke(ctx context.Context, id []byte) error {
	_, err := h.ask(ctx, ExitRequest{Command: "revoke", Label: hex.EncodeToString(id)})
	return err
}

// syncPolicy tells the child the Node's lending policy, name and choice
// to hide engine errors, which any may have changed since it started.
func (h *hostedExit) syncPolicy(ctx context.Context) error {
	var policy []exit.LendingPolicy
	if h.policy != nil {
		policy = h.policy(ctx)
	}
	h.mu.Lock()
	if h.policyTurn == nil {
		h.policyTurn = make(chan struct{}, 1)
	}
	turn := h.policyTurn
	h.mu.Unlock()
	select {
	case turn <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-turn }()
	if h.name != nil {
		if name := h.name(); name != "" {
			if _, err := h.ask(ctx, ExitRequest{Command: "name", Name: name}); err != nil {
				return err
			}
		}
	}
	if h.hideErrors != nil {
		if _, err := h.ask(ctx, ExitRequest{Command: "errors", HideEngineErrors: h.hideErrors()}); err != nil {
			return err
		}
	}
	if h.policy == nil {
		return nil
	}
	_, err := h.ask(ctx, ExitRequest{Command: "policy", Policy: policy})
	return err
}

// drainPoll is how often a drain asks whether the Exit's runs are done.
const drainPoll = time.Second

// Drain has the Exit refuse new runs, as busy, and waits, until ctx ends,
// for those running to finish: as the Node is about to restart for an
// update. resume takes runs again, should the Node not restart after all.
func (h *hostedExit) Drain(ctx context.Context) (resume func(), err error) {
	h.mu.Lock()
	enabled := h.cancel != nil
	h.mu.Unlock()
	if !enabled {
		return func() {}, nil
	}
	resume = func() {
		ctx, cancel := context.WithTimeout(context.Background(), controlTimeout)
		defer cancel()
		_, _ = h.ask(ctx, ExitRequest{Command: "resume"})
	}
	for {
		s, err := h.ask(ctx, ExitRequest{Command: "drain"})
		if err != nil || s == "0" {
			return resume, err
		}
		select {
		case <-ctx.Done():
			return resume, ctx.Err()
		case <-time.After(drainPoll):
		}
	}
}
