// Package claude drives Claude Code through its stream-json interface. Claude
// Code keeps its own transcripts; this package reads them but never writes.
package claude

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/internal/agentprocess"
	"github.com/openvandra/vandra/internal/app/internal/bridgeconv"
	"github.com/openvandra/vandra/internal/app/internal/uri"
)

// maxProcesses bounds how many Claude Code children are kept: past it, one
// at rest is closed to make room for another. maxWorking bounds them while
// none is at rest, as each may be working on a turn or in the background.
// Variables for tests.
var (
	maxProcesses = 32
	maxWorking   = 128
)

// errCarriesWork refuses a turn with different memory, effort or provider settings from
// those of a Claude Code an earlier Node left with work not known done,
// which runs the session until it is; another model it is switched to.
// errNoRoom refuses a turn needing a Claude Code of its own while as many
// run as may, none known done with its work: busy, with work in the
// background, or not yet confirmed idle. Ending one could end its work.
var errNoRoom = errors.New("claude: as many Claude Code processes run as may, and every one may still be working; send the message again in a little while")

// errReplayPending refuses a turn whose Claude Code, taken on from an
// earlier Node, has not given back all its holder said it kept.
var errReplayPending = errors.New("claude: Claude Code started before the Node restarted has not yet given back what it wrote meanwhile; send the message again in a moment")

var errCarriesWork = app.ErrEarlierWork

// replayWait bounds how long a turn waits for a Claude Code taken on from
// an earlier Node to have its replay read, as one of an earlier holder
// never says it has: past it, the turn runs on it as on one caught up,
// its holder having sent the replay right after greeting long before.
// Two Claude Codes on one session would write over each other's
// transcript, and ending it would end its work, so neither is done
// instead. A variable for tests.
var replayWait = 5 * time.Second

// finishing, if set, is called as a process marked as ending begins to be
// ended; for tests.
var finishing func(id string)

type Agent struct {
	LegacyIDs    []string
	sealing      map[string]bool
	unknownSeals map[string]bool
	// idLocks serialize vault reads by run ID, outside mu.
	idLocks map[string]*idLock
	// Per-agent fault injection for snapshot publication tests.
	sealStep func(string)
	sealSync func(*os.Root) error
	retries  map[string]*retryEntry
	// EngineOnly confines discovery probes as well as turns to the bridge sandbox.
	EngineOnly   bool
	subagentMu   sync.Mutex
	subagentEnds map[string]subagentEnd
	// Command runs Claude Code.
	Command string
	// Projects is the directory holding Claude Code's transcripts, one
	// folder per working directory.
	Projects string
	// Sessions, if set, is the directory where Claude Code lists its
	// running processes, for Elsewhere.
	Sessions string
	// Files, if set, is a directory of files sent with prompts, which
	// Claude Code may read as it does the session's own.
	Files string
	// Holds is the directory where Claude Code's holders serve, for the
	// next Node to find them; Holder runs a holder, as the vandra command
	// does with arguments. With no Holder, holders run within this process
	// and end with it.
	Holds  string
	Holder []string
	// Engine holds bridge runs, and bounded native transcripts.
	Engine string
	Vault  string
	// engineFolders are the project folders of the folders runs work in,
	// by how many runs work there: excluded from history before a CLI can
	// write there. engineSessions are the runs' sessions.
	engineFolders  map[string]int
	engineSessions map[string]bool
	// openings are what Claude Code adds after a session's first message,
	// by provider, model and request settings.
	openings       map[string]*opening
	openingFlights map[string]*openingFlight
	openingWG      sync.WaitGroup
	// windows are the engine's models' context windows, as answers said.
	windows bridgeconv.Windows
	// Session defaults can resolve differently even on the same provider.
	sessionWindows map[string]sessionWindow
	windowOrder    []string

	holdsOnce sync.Once
	holdsDir  string
	holdsErr  error

	mu    sync.Mutex
	procs map[string]*session
	// strays are the holders of Claude Codes not taken on, by session;
	// adopting has a lock for each socket being taken on, or to be again.
	strays   map[string]agentprocess.Server
	adopting map[string]*sync.Mutex
	// woke is told the sessions whose Claude Code begins a turn on its own;
	// tasked says which have background tasks running, and whether that is
	// known yet.
	woke   func(id string)
	tasked func(id string) (tasked, known bool)
	// settles is told the sessions whose Claude Code an earlier Node left
	// has ended, or is known done with its work.
	settles func(id string)
	// runs answer bridged conversations.
	runs     *bridgeconv.Runs[*run]
	runsOnce sync.Once
	// engineSwept says what runs of an earlier process left is gone.
	engineSwept   bool
	kept          map[string]*keptRun
	keptRefs      map[string]int
	keptTimer     *time.Timer
	keptRoot      string
	nativeKey     []byte
	nativeAccount string
	closing       bool
	// handover holds the sessions at rest with background tasks running,
	// as asked while the Node could still answer, for Detach.
	handover map[string]bool
	// retiring says retireLoop runs; retirePoke has it look again.
	retiring   bool
	retirePoke chan struct{}
	// listed caches History's summaries by transcript path.
	listed map[string]listing

	probeMu sync.Mutex
	probed  *probeResult
	// loginFailed is when a turn on Claude Code's own configuration last
	// found it signed out, in Unix nanoseconds.
	loginFailed atomic.Int64
}

type session struct {
	proc *process
	busy bool
	// used is when a turn last let go of it.
	used time.Time
	// retire says it was taken on from an earlier Node for the work it
	// had in the background: it goes once that work is done.
	retire bool
	// ending, while its process is being ended, is closed once it has
	// ended and the session is free for another; busy is set meanwhile.
	ending chan struct{}
	// endErr, set before ending closes, says why it may still run.
	endErr error
	// doneSince is since when its session has been known to have no
	// background tasks, as the retire loop last looked; zero while not.
	doneSince time.Time
}

// New returns an Agent running Claude Code as command, or as "claude" on
// PATH if command is empty, reading transcripts where Claude Code keeps
// them for this user.
func New(command string) (*Agent, error) {
	if command == "" {
		command = "claude"
	}
	dir := os.Getenv("CLAUDE_CONFIG_DIR")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		dir = filepath.Join(home, ".claude")
	}
	return &Agent{Command: command, Projects: filepath.Join(dir, "projects"), Sessions: filepath.Join(dir, "sessions")}, nil
}

// Transcript is s's own file: Claude Code copies what a fork keeps.
func (a *Agent) Transcript(s app.SessionRef) app.Transcript {
	return app.Transcript{Path: a.TranscriptPath(s)}
}

func (a *Agent) TranscriptPath(s app.SessionRef) string {
	// Claude Code names the folder after the directory's real path.
	dir, err := filepath.EvalSymlinks(s.Cwd)
	if err != nil {
		dir = s.Cwd
	}
	path := filepath.Join(a.Projects, projectFolder(dir), native(s)+".jsonl")
	if _, err := os.Stat(path); err == nil {
		return path
	}
	// A session that enters a worktree has its transcript moved to the
	// worktree's folder; the id names one transcript in any folder, and
	// Claude Code resumes it from there.
	if moved, _ := filepath.Glob(filepath.Join(a.Projects, "*", native(s)+".jsonl")); len(moved) > 0 {
		return moved[0]
	}
	return path
}

// native is Claude Code's id for s: the one bound, or for a new session one
// made from the Vandra id, anew each time the session was taken back, as
// the one made before is Claude Code's already.
func native(s app.SessionRef) string {
	if s.Native != "" {
		return s.Native
	}
	id, _ := uri.ParseID(s.ID)
	if s.Rewinds == 0 {
		return uuidString(hex.EncodeToString(id[:]))
	}
	sum := sha256.Sum256(fmt.Appendf(id[:], "/%d", s.Rewinds))
	return uuidString(hex.EncodeToString(sum[:16]))
}

func (*Agent) SupportsClaudeMemory() {}

func (*Agent) Forks() {}

type launchEnvironment struct {
	vars   []string
	digest string
	err    error
}

// Read the account token outside the agent lock. Hash the effective settings
// after provider overrides so in-place token rotations invalidate reuse.
func environmentFor(p *app.Provider) launchEnvironment {
	env, err := providerEnv(os.Environ(), p)
	if err != nil {
		return launchEnvironment{err: err}
	}
	// Shell and app launch metadata changes across Node restarts even when
	// the provider, sign-in, network and Claude configuration are identical.
	var relevant []string
	for _, entry := range env {
		key, _, _ := strings.Cut(entry, "=")
		key = strings.ToUpper(key)
		if settingsKeys[key] || strings.HasPrefix(key, "ANTHROPIC_") || strings.HasPrefix(key, "CLAUDE_CODE_") ||
			key == "CLAUDE_CONFIG_DIR" || key == "HOME" || key == "USERPROFILE" || key == "DISABLE_TELEMETRY" || key == "DISABLE_AUTOUPDATER" {
			relevant = append(relevant, entry)
		}
	}
	slices.Sort(relevant)
	sum := sha256.Sum256([]byte(strings.Join(relevant, "\x00")))
	return launchEnvironment{vars: env, digest: hex.EncodeToString(sum[:])}
}

// acquire returns s's process, starting one if needed, and marks it busy.
// One being ended is waited for, and then replaced.
// A process being ended is waited for, and then replaced; one taken on
// from an earlier Node is given to a turn only once what its holder
// replayed has been read, so that a turn it began meanwhile is held for
// this one rather than taken for its own.
func (a *Agent) acquire(ctx context.Context, s app.SessionRef) (*process, error) {
	installed := a.Installed()
	launch := environmentFor(s.Provider)
	bound := time.NewTimer(replayWait)
	defer bound.Stop()
	waited := false
	for {
		a.mu.Lock()
		p, wait, err := a.acquireLocked(ctx, s, installed, waited, launch)
		if wait == nil {
			return p, err
		}
		select {
		case <-wait:
		case <-bound.C:
			waited = true
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// acquireLocked is acquire, called with a.mu held, which it lets go of;
// it gives what to wait for before trying again where it cannot go on.
// waited says the turn has waited replayWait for the replay. Whether a
// session has background tasks is as the retire loop last learnt it: no
// turn waits on asking.
func (a *Agent) acquireLocked(ctx context.Context, s app.SessionRef, installed string, waited bool, launch launchEnvironment) (*process, <-chan struct{}, error) {
	var stale *process
	if a.closing {
		a.mu.Unlock()
		return nil, nil, errors.New("claude: agent closed")
	}
	if cur := a.procs[s.ID]; cur != nil && cur.ending != nil {
		a.mu.Unlock()
		return nil, cur.ending, nil
	}
	if cur := a.procs[s.ID]; cur != nil && !cur.busy && cur.proc != nil && cur.proc.alive() && !cur.proc.caughtUpNow() && !settled(cur) {
		// Not to be given to a turn yet, nor known done: what it began
		// may still be read. One of an earlier holder, which never says
		// it has, is given past the bound, its replay sent right after
		// greeting; one that said what it replays and has not sent it all
		// is kept, and the turn fails.
		switch {
		case !waited:
			a.mu.Unlock()
			return nil, cur.proc.caughtUp, nil
		case !cur.proc.replayUnknown:
			a.mu.Unlock()
			return nil, nil, errReplayPending
		}
	}
	key := providerKey(s.Provider)
	if a.procs == nil {
		a.procs = map[string]*session{}
	}
	if cur := a.procs[s.ID]; cur != nil {
		if cur.busy {
			a.mu.Unlock()
			return nil, nil, errors.New("claude: session already running a turn")
		}
		alive := cur.proc.alive()
		if alive && cur.proc.isOutstanding() {
			// Still in a turn its follower gave up on, which is followed
			// again as it goes on.
			a.mu.Unlock()
			return nil, nil, errTurnRunning
		}
		c := carryOf(cur, s, launch)
		same := c.sameRun && cur.proc.provider == key && c.sameEnv
		current := cur.proc.mcp.key == toolsKey(s.Tools) && cur.proc.installed == installed
		// Enabling or disabling idle compaction affects the next safe launch.
		// A policy change alone never ends work or blocks a new message.
		if cur.proc.idleCompact != s.IdleCompact && settled(cur) {
			current = false
		}
		switch {
		case c.carries && !c.sameEnv:
			// Leave outstanding work alone without sending it a new turn.
			a.mu.Unlock()
			return nil, nil, errCarriesWork
		case c.carries && !c.sameRun && c.switchable:
			// Only its model or effort differs: Claude Code switches a
			// running session's when asked, and goes on with the work it
			// carries.
			cur.busy = true
			p := cur.proc
			a.mu.Unlock()
			if err := switchSettings(ctx, p, s); err != nil {
				a.release(s)
				return nil, nil, fmt.Errorf("%w: %v", errCarriesWork, err)
			}
			return p, nil, nil
		case c.carries && !c.sameRun:
			a.mu.Unlock()
			return nil, nil, errCarriesWork
		case c.carries || alive && same && (!cur.retire && current || waking(cur)):
			// One that woke, or may be about to, carries the turn it begins;
			// one carrying work, or with a wakeup scheduled, with the tools
			// and program it has.
			cur.busy = true
			a.mu.Unlock()
			return cur.proc, nil, nil
		}
		// Gone, or started with another model, effort, provider, session or
		// tools, by a program since upgraded, or by an earlier Node and done
		// with its work: the next one resumes the session with this turn's.
		delete(a.procs, s.ID)
		stale = cur.proc
	}
	var evict *session
	var evictID string
	if len(a.procs) >= maxProcesses {
		if evictID = a.idlest(); evictID != "" {
			evict = a.procs[evictID]
			slog.Info("a Claude Code at rest is ended to make room for another session's", "session", evictID, "for", s.ID,
				"processes", len(a.procs), "most", maxProcesses, "rested", time.Since(evict.used).Round(time.Second), "alive", evict.proc.alive())
			evict.busy, evict.ending = true, make(chan struct{})
		}
		if evict == nil && len(a.procs) >= maxWorking {
			a.mu.Unlock()
			return nil, nil, errNoRoom
		}
	}
	slot := &session{busy: true}
	a.procs[s.ID] = slot
	a.mu.Unlock()
	if evict != nil {
		_ = a.finish(evictID, evict)
	}
	if stale != nil {
		stale.close()
	}

	err := launch.err
	var settings []string
	fallback := compactFallback(s)
	if err == nil {
		settings, err = sessionSettings(s.Provider, s.ClaudeAutoMemory, fallback)
	}
	if _, ok := forkEntry(s.ForkAt); err == nil && !ok {
		err = errors.New("claude: no transcript entry to fork at " + s.ForkAt)
	}
	socket, serr := a.socket(s.ID)
	if err == nil {
		err = serr
	}
	var p *process
	var resumes bool
	switch {
	case err != nil:
	case stale != nil:
		// This Node's own, just ended: its holder may linger a moment.
		err = endLeftover(ctx, socket)
	default:
		var midTurn bool
		p, midTurn, err = a.takeLeftover(ctx, socket, s)
		if p != nil {
			// Taken on from an earlier Node: left at rest, for the turn to
			// take once what its holder replayed has been read; or, in a
			// turn, for the Node to follow as one begun on its own.
			a.mu.Lock()
			slot.proc, slot.retire, slot.busy, slot.used = p, true, false, time.Now()
			a.watchWoken(s, p)
			a.retireOnExit(p)
			go p.read(p.h.Output())
			a.mu.Unlock()
			a.startRetiring()
			if midTurn {
				return nil, nil, errTurnRunning
			}
			return nil, p.caughtUp, nil
		}
		if err != nil {
			a.markStray(s.ID, socket)
		}
	}
	if err == nil {
		noteSession(socket, s.ID)
		env := compactEnv(memoryEnv(launch.vars, s.ClaudeAutoMemory), fallback)
		args := a.args(s, settings)
		resumes = slices.ContainsFunc(args, func(arg string) bool { return strings.HasPrefix(arg, "--resume=") })
		p, err = start(ctx, a.Holder, socket, a.Command, args, env, s.Cwd, s.Tools, false)
	}
	if err == nil {
		if err = checkSettings(ctx, p, s); err != nil {
			p.kill()
		}
	}
	if err == nil {
		p.mu.Lock()
		p.mode = mode(s)
		p.memory = s.ClaudeAutoMemory
		p.idleCompact = s.IdleCompact
		p.model, p.effort, p.provider = s.Model, s.Effort, key
		p.native = s.Native
		p.installed = installed
		p.environment = launch.digest
		p.session = s.ID
		// Claude Code takes up some of what a resumed conversation scheduled;
		// one that does not list it as it starts leaves it unknown.
		p.wakeups.known = p.wakeups.known || !resumes
		p.wakeups.fresh = !resumes
		p.mu.Unlock()
		p.keep()
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err != nil {
		delete(a.procs, s.ID)
		return nil, nil, err
	}
	slot.proc = p
	a.watchWoken(s, p)
	a.startRetiringLocked()
	return p, nil, nil
}

func (a *Agent) release(s app.SessionRef) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if cur := a.procs[s.ID]; cur != nil {
		cur.busy, cur.used = false, time.Now()
		// What it left running is learnt soon, as a turn may have started
		// background tasks or ended the last.
		cur.doneSince = time.Time{}
	}
	a.pokeRetireLocked()
}

// noTasks says whether session id is known to have no background tasks
// running; it is asked without a.mu held, as asking may take a while.
// Not known, as before the Node has read its transcript, it has them.
func (a *Agent) noTasks(id string) bool {
	a.mu.Lock()
	tasked := a.tasked
	a.mu.Unlock()
	if tasked == nil {
		return false
	}
	t, known := tasked(id)
	return known && !t
}

// finish ends cur's process, marked as ending for session id, and what
// its holder leaves; then forgets cur, letting a turn waiting for it go
// on. An error says that something may still run; the session is free all
// the same, and stopping it again tries again.
func (a *Agent) finish(id string, cur *session) error {
	if finishing != nil {
		finishing(id)
	}
	var err error
	if cur.proc != nil {
		err = cur.proc.endIdle()
	}
	if socket, serr := a.socket(id); serr == nil {
		err = errors.Join(err, endLeftover(context.Background(), socket))
		if err == nil {
			_ = os.Remove(socket + sessionFile)
		} else {
			// Still listed, to be stopped again.
			a.markStray(id, socket)
		}
	}
	if err != nil {
		slog.Warn("a session's Claude Code may still run", "session", id, "error", err)
	}
	a.mu.Lock()
	if a.procs[id] == cur {
		delete(a.procs, id)
	}
	cur.endErr = err
	settles := a.settles
	a.mu.Unlock()
	close(cur.ending)
	if cur.retire && settles != nil {
		settles(id)
	}
	return err
}

// PruneAround has room made first from sessions tasked says have no
// background tasks running.
func (a *Agent) PruneAround(tasked func(id string) (tasked, known bool)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.tasked = tasked
}

// idlest is the session whose process has gone longest without a turn,
// among those that may be ended to make room: ended already, or at rest
// and known done with any work of their own, as settled says. One that may
// carry work, or whose tasks are not known, is never ended for room, nor
// one with a wakeup scheduled: the Node, which can tell its session, ends
// those there are too many of.
// Called with a.mu held.
func (a *Agent) idlest() string {
	var id string
	for k, cur := range a.procs {
		if cur.busy || cur.ending != nil || cur.proc == nil || !settled(cur) || waking(cur) {
			continue
		}
		if id == "" || cur.used.Before(a.procs[id].used) {
			id = k
		}
	}
	return id
}

func (a *Agent) args(s app.SessionRef, settings []string) []string {
	args := []string{
		"--print", "--verbose",
		"--input-format", "stream-json", "--output-format", "stream-json",
		"--include-partial-messages", "--replay-user-messages",
		"--permission-prompt-tool", "stdio",
		// Given explicitly, so settings cannot choose another mode; full
		// access is allowed so that the session can be switched to it.
		"--permission-mode", mode(s), "--allow-dangerously-skip-permissions",
	}
	args = append(args, settingsArgs(s)...)
	args = append(args, settings...)
	if a.Files != "" {
		args = append(args, "--add-dir", a.Files)
	}
	id := native(s)
	if _, err := os.Stat(a.TranscriptPath(s)); err == nil {
		return append(args, "--resume="+id)
	}
	if s.ForkFrom != "" {
		args = append(args, "--resume="+s.ForkFrom, "--fork-session", "--session-id="+id)
		if entry, _ := forkEntry(s.ForkAt); entry != "" {
			// What follows the entry, its turn's last kept, is left out.
			args = append(args, "--resume-session-at="+entry)
		}
		return args
	}
	return append(args, "--session-id="+id)
}

// letGo lets go of s's Claude Code, which carries on with its turn for
// the next Node.
func (a *Agent) letGo(s app.SessionRef, p *process) {
	a.mu.Lock()
	if cur := a.procs[s.ID]; cur != nil && cur.proc == p {
		delete(a.procs, s.ID)
	}
	a.mu.Unlock()
	p.detach()
}

// forkEntry is the transcript entry the item at comes from, whose uuid
// its id starts with; an empty at keeps the whole transcript.
func forkEntry(at string) (string, bool) {
	if at == "" {
		return "", true
	}
	entry, _, _ := strings.Cut(at, "/")
	return entry, entryID.MatchString(entry)
}

// entryID is how a transcript entry is named: a usage item's id, which
// names a request, is not one.
var entryID = regexp.MustCompile(`^[0-9A-Za-z_-]+$`)

func (a *Agent) ExitStorage() (string, string) { return a.Engine, a.Vault }
