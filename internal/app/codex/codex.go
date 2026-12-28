// Package codex drives Codex sessions through app-server, and
// projects their transcripts from Codex's own rollout files.
package codex

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/internal/bridgeconv"
)

// minVersion is the oldest Codex whose rollouts record items by the ids
// app-server streams them under.
var minVersion = [3]int{0, 163, 0}

type Agent struct {
	// EngineOnly confines account and model probes to engine processes.
	EngineOnly bool
	// Command is the codex executable.
	Command string
	// Home is Codex's home, where its settings and rollouts live.
	Home string
	// EngineState is Vandra's directory for the state DB of engine
	// processes, never Home.
	EngineState  string
	engineRootID []byte
	// Private runs app-server as the Node's own process rather than the
	// shared daemon, which Codex will not start with administrator rights.
	Private bool

	mu  sync.Mutex
	rpc *rpc
	// loaded holds the threads this connection has started or resumed,
	// with the provider each runs with; loadedMCP holds each thread's
	// external MCP servers digest.
	loaded    map[string]string
	loadedMCP map[string]string
	// owned records the latest turn id this Agent started on each thread
	// (value: sessionID + "\x00" + turnID), bounded by maxActive.
	owned map[string]string
	// paths caches rollout files by thread id.
	paths map[string]string
	// children are the subagents' threads, by the call that spawned each.
	children map[string]string
	// models is what model/list last said.
	models []nativeModel
	// live are the turns running, by session id, to steer.
	live map[string]*turn
	// runs are the threads answering bridged conversations; closing is
	// set while Close ends them.
	runs        *bridgeconv.Runs[*run]
	runsOnce    sync.Once
	scratchOnce sync.Once
	scratchErr  error
	// windows are the engine's models' context windows, as Codex said.
	windows      bridgeconv.Windows
	closing      bool
	engineClosed chan struct{}
	// dial connects to app-server; nil selects the local server for Home.
	dial func(ctx context.Context) (wire, error)
	// starting is the connection being made, if any.
	starting *starting
	// warming fills the engine's state DB, once warmed has not.
	warming *warming
	warmed  bool
}

// New runs codex as command, or as found on PATH if command is empty, with
// its home ($CODEX_HOME or ~/.codex).
func New(command string) (*Agent, error) {
	cmd, err := command, error(nil)
	if cmd == "" {
		if cmd, err = exec.LookPath("codex"); err != nil {
			return nil, err
		}
	}
	home := os.Getenv("CODEX_HOME")
	if home == "" {
		dir, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		home = filepath.Join(dir, ".codex")
	}
	return &Agent{Command: cmd, Home: home, Private: elevated()}, nil
}

func (a *Agent) env() []string {
	return append(app.CleanAgentEnv(os.Environ()), "CODEX_HOME="+a.Home)
}

// Close ends bridged runs and drops the adapter's connection; its daemon
// keeps running, but a private app-server ends.
func (a *Agent) Close() {
	a.closeAllRuns()
	a.stopWarming()
	a.mu.Lock()
	s := a.starting
	a.mu.Unlock()
	if s != nil {
		s.cancel()
		<-s.done
	}
	a.mu.Lock()
	r := a.rpc
	a.rpc = nil
	a.mu.Unlock()
	if r != nil {
		r.close()
	}
}

// connect returns a live connection to app-server, starting it and
// connecting again as needed.
func (a *Agent) connect(ctx context.Context) (*rpc, error) {
	a.mu.Lock()
	if a.rpc != nil && a.rpc.alive() {
		r := a.rpc
		a.mu.Unlock()
		return r, nil
	}
	s := a.starting
	if s == nil {
		s = a.startConnecting()
	}
	a.mu.Unlock()
	select {
	case <-s.done:
		return s.rpc, s.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
func handshake(ctx context.Context, r *rpc) error {
	var init struct {
		UserAgent string `json:"userAgent"`
	}
	err := r.call(ctx, "initialize", map[string]any{
		"capabilities": map[string]any{"experimentalApi": true},
		"clientInfo":   map[string]any{"name": "vandra", "title": "Vandra", "version": "0"},
	}, &init)
	if err != nil {
		return err
	}
	v, ok := version(init.UserAgent)
	if !ok || less(v, minVersion) {
		return fmt.Errorf("codex: need Codex %d.%d.%d or later, have %q", minVersion[0], minVersion[1], minVersion[2], init.UserAgent)
	}
	return r.notify(ctx, "initialized", map[string]any{})
}

// version reads x.y.z from a user agent such as "vandra/0.163.0 (...)".
func version(ua string) ([3]int, bool) {
	var v [3]int
	_, rest, ok := strings.Cut(ua, "/")
	if !ok {
		return v, false
	}
	rest, _, _ = strings.Cut(rest, " ")
	parts := strings.Split(rest, ".")
	if len(parts) != 3 {
		return v, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			return v, false
		}
		v[i] = n
	}
	return v, true
}

func less(a, b [3]int) bool {
	for i := range a {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return false
}

// TranscriptPath is the rollout file of s's thread. Before the thread
// exists, or while its file cannot be found or does not match s.Native in its
// session_meta, it names no file.
func (a *Agent) TranscriptPath(s app.SessionRef) string {
	if !validThread(s.Native) {
		return filepath.Join(a.Home, "sessions", "none")
	}
	a.mu.Lock()
	p := a.paths[s.Native]
	a.mu.Unlock()
	if p != "" {
		if st, err := os.Stat(p); err == nil && st.Size() > 0 {
			if _, ok := readRolloutMeta(p, s.Native); !ok {
				a.forgetPath(s.Native, p)
				return filepath.Join(a.Home, "sessions", "none")
			}
		}
		return p
	}
	matches, _ := filepath.Glob(filepath.Join(a.Home, "sessions", "*", "*", "*", "rollout-*-"+s.Native+".jsonl"))
	if len(matches) != 1 {
		return filepath.Join(a.Home, "sessions", "none")
	}
	if _, ok := readRolloutMeta(matches[0], s.Native); !ok {
		return filepath.Join(a.Home, "sessions", "none")
	}
	a.remember(s.Native, matches[0])
	return matches[0]
}

// resolveUniqueRollout locates threadID's rollout on disk, always re-checking
// glob uniqueness (even if a path was cached) and verifying that the file's
// leading session_meta.payload.id matches threadID.
func (a *Agent) resolveUniqueRollout(threadID string) (string, rolloutMeta, bool) {
	if !validThread(threadID) {
		return "", rolloutMeta{}, false
	}
	a.mu.Lock()
	cached := a.paths[threadID]
	a.mu.Unlock()

	matches, _ := filepath.Glob(filepath.Join(a.Home, "sessions", "*", "*", "*", "rollout-*-"+threadID+".jsonl"))
	if len(matches) > 1 {
		a.forgetPath(threadID, cached)
		return "", rolloutMeta{}, false
	}
	var candidate string
	switch {
	case len(matches) == 1:
		candidate = matches[0]
		if cached != "" && filepath.Clean(cached) != filepath.Clean(candidate) {
			if _, err := os.Stat(cached); err == nil {
				a.forgetPath(threadID, cached)
				return "", rolloutMeta{}, false
			}
		}
	case cached != "":
		candidate = cached
	default:
		return "", rolloutMeta{}, false
	}
	meta, ok := readRolloutMeta(candidate, threadID)
	if !ok {
		a.forgetPath(threadID, cached)
		return "", rolloutMeta{}, false
	}
	a.remember(threadID, candidate)
	return candidate, meta, true
}

// validThread reports whether id can name a rollout file.
func validThread(id string) bool {
	return id != "" && !strings.ContainsAny(id, `/\*?[`)
}

// maxPaths bounds the rollout path cache.
const maxPaths = 1024

func (a *Agent) remember(thread, path string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.paths == nil || len(a.paths) >= maxPaths {
		a.paths = map[string]string{}
	}
	a.paths[thread] = path
}

func (a *Agent) forgetPath(thread, path string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if cur, ok := a.paths[thread]; ok && (path == "" || cur == path) {
		delete(a.paths, thread)
	}
}

func (a *Agent) noteOwnedTurn(sessionID, thread, turnID string) {
	if thread == "" || turnID == "" {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.owned == nil || len(a.owned) >= maxActive {
		a.owned = map[string]string{}
	}
	a.owned[thread] = sessionID + "\x00" + turnID
}

func (a *Agent) ownsTurn(sessionID, thread, turnID string) bool {
	if thread == "" || turnID == "" {
		return false
	}
	a.mu.Lock()
	got := a.owned[thread]
	a.mu.Unlock()
	return got == sessionID+"\x00"+turnID
}

var errPolicy = errors.New("codex: thread does not have the policy Vandra asked for")

func (a *Agent) ExitStorage() (string, string) { return a.EngineState, "" }
