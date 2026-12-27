// Package acpagent runs an agent that speaks the Agent Client Protocol as
// a Vandra agent: one program per agent, its sessions multiplexed on it,
// what each turn shows kept in a transcript of the plugin's own. It does
// only what the agent's initialize says it can: no history without
// session/list, no going on with a session after a restart without
// session/resume or session/load.
package acpagent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/acp"
	"github.com/openvandra/vandra/internal/apppb"
)

const (
	// startTimeout bounds starting the program and its initialize.
	startTimeout = 30 * time.Second
	// callTimeout bounds a call made outside a turn.
	callTimeout = 30 * time.Second
	// maxOpen bounds the sessions kept open on the program; the least
	// recently used is closed past it.
	maxOpen = 32
	// maxHistory bounds the pages of session/list read for history.
	maxHistory = 20
)

// ErrCannotContinue is a session the agent cannot go on with, since its
// program restarted and it offers neither resuming nor loading.
var ErrCannotContinue = errors.New("acpagent: the agent cannot go on with this session after a restart")

// Config says how to run an agent.
type Config struct {
	// Lazy defers starting the program until an operation needs it.
	Lazy bool
	// Name is the agent's, for people.
	Name    string
	Command acp.Command
	// Dir is the plugin's own directory: transcripts are kept in it unless
	// TranscriptDir is set.
	Dir string
	// TranscriptDir, when set, holds the transcripts subdirectory instead of Dir.
	TranscriptDir string
	// HoldKey, when set, is hashed to name the holder Unix socket instead of
	// Dir so multiple accounts within one plugin use distinct holders.
	HoldKey string
	// AccountID identifies the account owning this agent's holder; recorded in
	// the holder tag and verified before adopting a held process.
	AccountID string
	// AllowProvider permits turns whose SessionRef carries a Provider, for
	// wrappers that validate and route providers themselves.
	AllowProvider bool
	// Version is Vandra's, said to the agent with its name.
	Version string
	// Holds is the directory of Unix sockets this agent's holder and MCP
	// endpoints serve on; empty uses a temporary directory for this process.
	// Unused on Windows.
	Holds string
	// Holder runs a detached holder process; empty runs the holder within
	// this process. Unused on Windows.
	Holder []string
	// Inspectable enables a read-only holder inspect socket so callers can
	// check leftover holders without attaching. Unused on Windows.
	Inspectable bool
	// ExtraFiles are inherited by a short-lived agent run by the in-process Unix holder.
	ExtraFiles []*os.File
}

// Agent is an ACP agent as an app.Agent.
type Agent struct {
	cfg Config

	// Levels, if set before use, are the session levels, each run in the
	// mode Modes names for it; the agent's current_mode_update moves a
	// session to the level of the mode. Unset, sessions run at one level,
	// asking as the agent decides.
	Levels []*apppb.PermissionLevel
	Modes  map[string]string
	// ModeFallback names a less permissive mode to use when a session
	// explicitly offers it and omits the requested mode.
	ModeFallback map[string]string
	// ModelOption and EffortOption name the select config option IDs or
	// categories a session's model and effort set; empty, they cannot be
	// chosen.
	ModelOption, EffortOption string
	// CheckResumedModel treats named choices on resume/load as authoritative
	// even when the session still reports a removed model as current.
	CheckResumedModel bool
	// Setup, if set, is told what each session the agent opens says of
	// itself; fresh says it is new, so its model is the agent's default.
	Setup func(setup acp.SessionSetup, fresh bool)
	// DefaultModel, if set, names the model a new session starts on, which
	// a session choosing no model is returned to; empty if not known.
	DefaultModel func() string
	// DefaultEffort, if set, returns the effort a model starts on and
	// whether that default has been observed (empty with known=true means
	// the model reported no default effort).
	DefaultEffort func(model string) (string, bool)
	// KeepDefaultEffort, if set, records the default effort observed for
	// model on a clean session (including empty for negative caching).
	KeepDefaultEffort func(model, effort string)
	// Config, if set, is told when a session's config options change.
	Config func([]acp.ConfigOption)
	// Started, if set, is called as each turn starts, its session open,
	// to report to out.
	Started func(ctx context.Context, out app.Output) error
	// Used, if set, is told what each turn's requests used, as the agent
	// said when the turn ended, interrupted or not.
	Used func(acp.PromptUsage)
	// ResolveModel, if set, maps an ACP model option id to its canonical
	// catalog (provider, model) pair for usage pricing and family lookup.
	ResolveModel func(raw string) (provider, model string)
	// OnIdle, if set, is called whenever the last in-flight or detached turn
	// finishes and the agent has no remaining work.
	OnIdle func()

	mu       sync.Mutex
	proc     *proc
	inFlight int
	// closing, if set, is closed once the program StopIfIdle is ending has
	// ended.
	closing chan struct{}
	// cur is proc, read without waiting for a program starting.
	cur  atomic.Pointer[proc]
	held holdsState
	// left are the sessions whose turns this plugin left running for the
	// next, by the agent's id: what they say until it lets go is theirs.
	left sync.Map

	sinks    sinks
	loading  loads
	commands commandCache

	defEffortsMu    sync.Mutex
	defEfforts      map[string]string
	defEffortsKnown map[string]bool
	probeFlight     map[string]*effortProbe
}

type effortProbe struct {
	done   chan struct{}
	effort string
	err    error
}

// proc is the agent's program running and what it opened.
type proc struct {
	tagMu sync.Mutex
	p     *acp.Process
	init  acp.InitializeResponse
	open  *openSessions
}

func (c Config) transcriptRoot() string {
	if c.TranscriptDir != "" {
		return c.TranscriptDir
	}
	return c.Dir
}

// New prepares the agent and, unless Lazy, starts its program to learn
// what it can do.
func New(ctx context.Context, cfg Config) (*Agent, error) {
	if err := os.MkdirAll(filepath.Join(cfg.transcriptRoot(), transcriptsDir), 0o700); err != nil {
		return nil, err
	}
	a := &Agent{cfg: cfg}
	a.sinks.m = map[string]sink{}
	a.loading.m = map[string]bool{}
	a.commands.m = map[string][]*apppb.Command{}
	if !cfg.Lazy {
		if _, err := a.process(ctx); err != nil {
			return nil, err
		}
	}
	return a, nil
}

// Initialized is what the agent's initialize said.
func (a *Agent) Initialized() acp.InitializeResponse {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.proc == nil {
		return acp.InitializeResponse{}
	}
	return a.proc.init
}

// Process is the agent's program, started again if it ended.
func (a *Agent) Process(ctx context.Context) (*acp.Process, error) {
	p, err := a.process(ctx)
	if err != nil {
		return nil, err
	}
	return p.p, nil
}

func (a *Agent) process(ctx context.Context) (*proc, error) {
	if err := a.lockStopped(ctx); err != nil {
		return nil, err
	}
	defer a.mu.Unlock()
	if a.proc != nil {
		select {
		case <-a.proc.p.Done():
			a.proc.open.closeMCP()
			a.proc.p.Close()
			a.proc = nil
		default:
			return a.proc, nil
		}
	}
	if p, err := a.adoptHeldLocked(ctx); err != nil {
		return nil, err
	} else if p != nil {
		return p, nil
	}
	p, err := a.startProc(ctx)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", a.cfg.Name, err)
	}
	ctx, cancel := context.WithTimeout(ctx, startTimeout)
	defer cancel()
	init, err := p.Initialize(ctx, acp.Implementation{Name: "vandra", Title: "Vandra", Version: a.cfg.Version})
	if err != nil {
		p.Close()
		if perr := p.Err(); perr != nil && !errors.Is(err, context.DeadlineExceeded) {
			err = perr
		}
		return nil, fmt.Errorf("%s: initialize: %w", a.cfg.Name, err)
	}
	if init.ProtocolVersion != acp.ProtocolVersion {
		p.Close()
		return nil, fmt.Errorf("%s: protocol version %d, not %d", a.cfg.Name, init.ProtocolVersion, acp.ProtocolVersion)
	}
	a.proc = &proc{p: p, init: init, open: newOpenSessions()}
	a.cur.Store(a.proc)
	return a.proc, nil
}

// Close ends the agent's program.
func (a *Agent) Close() {
	a.mu.Lock()
	p := a.proc
	a.proc = nil
	a.cur.Store(nil)
	a.clearDetachedLocked()
	a.mu.Unlock()
	if p != nil {
		p.open.closeMCP()
		p.p.Close()
	}
	a.cleanupHolds()
}

// Running reports whether the agent currently has a live program attached.
func (a *Agent) Running() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.proc == nil {
		return false
	}
	select {
	case <-a.proc.p.Done():
		return false
	default:
		return true
	}
}

// Busy reports whether the agent has any in-flight turn or activity,
// unclaimed detached turn, or active session sink.
func (a *Agent) Busy() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.inFlight > 0 || a.heldBusyLocked() || !a.sinks.empty()
}

// EnterActivity marks a non-turn activity (such as model discovery) as
// in-flight so StopIfIdle does not stop the process mid-operation, and
// triggers OnIdle once all work finishes.
func (a *Agent) EnterActivity() func() {
	return a.enterTurn()
}

// StopIfIdle ends the agent's program when no turn is in flight or held,
// keeping the agent usable for future turns. It returns false if work is active.
func (a *Agent) StopIfIdle() bool {
	a.mu.Lock()
	if a.inFlight > 0 || a.heldBusyLocked() || !a.sinks.empty() {
		a.mu.Unlock()
		return false
	}
	p := a.proc
	if p == nil {
		a.mu.Unlock()
		return true
	}
	stopped := make(chan struct{})
	a.closing = stopped
	a.proc = nil
	a.cur.Store(nil)
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.closing = nil
		a.mu.Unlock()
		close(stopped)
	}()
	p.open.closeMCP()
	p.p.Close()
	return true
}

// CloseSession closes native on the resident process so it cannot continue
// holding or writing the session's files. If the process is idle, it is also
// stopped to release any open SQLite handles. Returns an error if native is
// currently busy or cannot be closed while another turn runs on the process.
func (a *Agent) CloseSession(ctx context.Context, native string) error {
	if native == "" {
		return nil
	}
	if a.sinks.get(native) != nil {
		return errors.New("acpagent: the session is busy")
	}
	if _, left := a.left.Load(native); left {
		return errors.New("acpagent: the session is busy")
	}
	// A program still ending may be writing this session yet.
	if err := a.lockStopped(ctx); err != nil {
		return err
	}
	if a.heldBusyNativeLocked(native) {
		a.mu.Unlock()
		return errors.New("acpagent: the session is busy")
	}
	p := a.proc
	a.mu.Unlock()
	if p != nil {
		select {
		case <-p.p.Done():
			p = nil
		default:
		}
	}
	if p == nil {
		return CheckHeldSessionIdle(ctx, a.cfg.Holds, cmp.Or(a.cfg.HoldKey, a.cfg.Dir), a.cfg.AccountID, native)
	}
	if p.open.get(native) != nil {
		if p.init.AgentCapabilities.CanClose() {
			cctx, cancel := context.WithTimeout(ctx, callTimeout)
			err := p.p.CloseSession(cctx, native)
			cancel()
			if err != nil {
				select {
				case <-p.p.Done():
				default:
					if !a.StopIfIdle() {
						return fmt.Errorf("%s: closing session: %w", a.cfg.Name, err)
					}
					return nil
				}
			}
			p.open.forget(native)
			a.syncTag(p)
		} else if !a.StopIfIdle() {
			return errors.New("acpagent: cannot close session while another turn is running on this account")
		} else {
			return nil
		}
	}
	// Release any lingering SQLite/presence handles when no other turn uses the process.
	a.StopIfIdle()
	return nil
}

// lockStopped locks a.mu once no program is being ended by StopIfIdle, so a
// new turn neither attaches to a program on its way out nor starts a second
// one beside it. The caller unlocks a.mu unless an error is returned.
func (a *Agent) lockStopped(ctx context.Context) error {
	for {
		a.mu.Lock()
		stopped := a.closing
		if stopped == nil {
			return nil
		}
		a.mu.Unlock()
		select {
		case <-stopped:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (a *Agent) enterTurn() func() {
	a.mu.Lock()
	a.inFlight++
	a.mu.Unlock()
	return func() {
		a.mu.Lock()
		a.inFlight--
		idle := a.inFlight == 0 && !a.heldBusyLocked() && a.sinks.empty() && a.proc != nil
		cb := a.OnIdle
		a.mu.Unlock()
		if idle && cb != nil {
			cb()
		}
	}
}

func (a *Agent) notifyIdle() {
	a.mu.Lock()
	idle := a.inFlight == 0 && !a.heldBusyLocked() && a.sinks.empty() && a.proc != nil
	cb := a.OnIdle
	a.mu.Unlock()
	if idle && cb != nil {
		cb()
	}
}

// Permissions are the Levels, or the one level of asking as the agent
// decides.
func (a *Agent) Permissions() []*apppb.PermissionLevel {
	if len(a.Levels) > 0 {
		return a.Levels
	}
	return []*apppb.PermissionLevel{{
		Id: defaultLevel, Label: "Agent decides", Description: "Asks before what the agent asks about",
		Risk: apppb.PermissionRisk_PERMISSION_RISK_ASK,
	}}
}

const defaultLevel = "agent"

// History lists the agent's sessions, where it lists them.
func (a *Agent) History(ctx context.Context, limit int) ([]app.Past, error) {
	p, err := a.process(ctx)
	if err != nil {
		return nil, err
	}
	if !p.init.AgentCapabilities.CanList() {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	var out []app.Past
	cursor := ""
	for range maxHistory {
		page, err := p.p.ListSessions(ctx, acp.ListSessionsRequest{Cursor: cursor})
		if err != nil {
			return out, err
		}
		for _, s := range page.Sessions {
			updated, _ := time.Parse(time.RFC3339, s.UpdatedAt)
			out = append(out, app.Past{Native: s.SessionID, Cwd: s.Cwd, Title: s.Title, Updated: updated})
			if len(out) >= limit {
				return out, nil
			}
		}
		if page.NextCursor == "" || page.NextCursor == cursor {
			break
		}
		cursor = page.NextCursor
	}
	return out, nil
}

// Update routes a session's update to its turn or load, if one runs.
func (a *Agent) Update(n acp.SessionNotification) {
	switch n.Update.SessionUpdate {
	case acp.UpdateCommands:
		a.commands.set(n.SessionID, commandsOf(n.Update.AvailableCommands))
	case acp.UpdateMode:
		// The mode a level is put in force by is compared with this, so it
		// follows every move the agent makes, in a turn or not.
		if p := a.cur.Load(); p != nil {
			n.Update.CurrentModeID = p.open.reportedMode(n.SessionID, n.Update.CurrentModeID)
		}
	case acp.UpdateConfig:
		if p := a.cur.Load(); p != nil && p.open.setConfig(n.SessionID, n.Update.ConfigOptions, a.ModelOption) {
			a.syncTag(p)
		}
		if a.Config != nil {
			a.Config(n.Update.ConfigOptions)
		}
	}
	if s := a.sinks.get(n.SessionID); s != nil {
		s.update(n.Update)
		return
	}
	if unasked(n.Update.SessionUpdate) {
		a.stopUnasked(n.SessionID, n.Update.SessionUpdate)
	}
}

// unasked says an update, coming for a session no turn follows, is of a
// turn the agent began by itself, as one may on loading a session it
// last stopped in the middle of.
func unasked(kind string) bool {
	switch kind {
	case acp.UpdateAgentChunk, acp.UpdateThoughtChunk, acp.UpdateToolCall, acp.UpdateToolCallDelta, acp.UpdatePlan, acp.UpdateUsage:
		return true
	}
	return false
}

// stopUnasked cancels a turn the agent began by itself in a session this
// program opened: no one asked for it, and it may run tools. A cancel
// may come before the agent's turn has begun and do nothing, so each
// tool call is cancelled again; other updates, at most once a second. A
// turn left running for the next plugin is not one: it goes on saying
// things until this plugin lets go of the agent.
func (a *Agent) stopUnasked(id, kind string) {
	p := a.cur.Load()
	if p == nil {
		return
	}
	if _, left := a.left.Load(id); left {
		return
	}
	tool := kind == acp.UpdateToolCall || kind == acp.UpdateToolCallDelta
	if !p.open.stopping(id, time.Now(), tool) {
		return
	}
	_ = p.p.Cancel(id)
}

// RequestPermission asks the person following the session's turn; with
// none, it is cancelled.
func (a *Agent) RequestPermission(ctx context.Context, r acp.RequestPermissionRequest) (acp.Outcome, error) {
	if s := a.sinks.get(r.SessionID); s != nil {
		return s.permit(ctx, r)
	}
	return acp.Outcome{}, nil
}

// sink is what a session's updates go to while a turn or load runs.
type sink interface {
	update(acp.SessionUpdate)
	permit(ctx context.Context, r acp.RequestPermissionRequest) (acp.Outcome, error)
}

type sinks struct {
	mu sync.Mutex
	m  map[string]sink
}

func (s *sinks) get(id string) sink {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.m[id]
}

// claim makes k the session's sink, failing while another holds it.
func (s *sinks) claim(id string, k sink) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m[id] != nil {
		return errors.New("acpagent: the session is busy")
	}
	s.m[id] = k
	return nil
}

// swap gives the session held by from to to.
func (s *sinks) swap(id string, from, to sink) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m[id] == from {
		s.m[id] = to
	}
}

func (s *sinks) drop(id string, k sink) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m[id] == k {
		delete(s.m, id)
	}
}

func (s *sinks) empty() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.m) == 0
}
