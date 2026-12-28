package agentplugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"reflect"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/internal/hidden"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/bridge"
	"google.golang.org/protobuf/proto"
)

const (
	// startTimeout bounds starting a plugin and its answer to initialize.
	startTimeout = 30 * time.Second
	// callTimeout bounds a call the Node makes without a context of its
	// own, as reading a transcript's line.
	callTimeout = 30 * time.Second
	// restartAfter is how soon a plugin that stopped is started again.
	restartAfter = time.Second
	// stopWait is how long a plugin has to end once told to stop.
	stopWait = 5 * time.Second
	// maxLogLine bounds a line the plugin writes to standard error.
	maxLogLine = 64 << 10
)

// Plugin is an agent run as a plugin: an app.Agent whose optional
// interfaces are those the plugin declares. It starts the plugin again,
// at the next call, if its process ends.
type Plugin struct {
	textOnly bool
	name     string
	argv     []string
	init     Init
	log      *slog.Logger

	mu      sync.Mutex
	c       *conn
	stdin   io.Closer
	info    *apppb.PluginInfo
	started time.Time
	closed  bool
	// lost is why the plugin first stopped with nobody having asked it to.
	lost error
	// woke is told a session as the plugin reports one beginning a turn on
	// its own; tasked answers the plugin which sessions have background
	// tasks running. Both are registered again when the plugin restarts.
	woke   func(id string)
	tasked func(id string) (tasked, known bool)
	// settled is told a session whose earlier work may have ended, or ""
	// for all, as when the plugin starts again; registered again then.
	settled func(id string)

	outs           sync.Map // out id → *opened
	signIns        sync.Map // out id → func(app.SignInChallenge) error
	accountSignIns sync.Map // out id → func(context.Context, app.SignInChallenge) (string, error)
	bridges        sync.Map // out id → func(*apppb.BridgeEvent) error
	terminals      sync.Map // out id → *pluginTerminal
	nextOut        atomic.Int64
}

// ErrStartupPanic identifies a fault in the plugin's code, reported as it
// ended during initialization.
var ErrStartupPanic = errors.New("plugin panicked during initialization")

// Start starts the plugin run by argv, giving it dir, and returns once it
// has said what it can do; an error, as from initialize, says the agent
// cannot run here.
func Start(ctx context.Context, name string, argv []string, init Init) (*Plugin, error) {
	p := &Plugin{name: name, argv: argv, init: init, log: slog.With("agent", name)}
	if _, err := p.conn(ctx); err != nil {
		return nil, err
	}
	return p, nil
}

// conn is the plugin's conversation, starting the plugin where it is not
// running.
func (p *Plugin) conn(ctx context.Context) (*conn, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.connLocked(ctx)
}

func (p *Plugin) connLocked(ctx context.Context) (*conn, error) {
	if p.closed {
		return nil, ErrStopped
	}
	// Stopped as soon as its calls fail, before run has finished: a call
	// made just after a turn saw it stop starts it again.
	if p.c != nil && !p.c.stopped() {
		return p.c, nil
	}
	p.noteLost()
	if wait := restartAfter - time.Since(p.started); !p.started.IsZero() && wait > 0 {
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return nil, context.Cause(ctx)
		}
	}
	p.started = time.Now()
	cmd := hidden.Command(p.argv[0], p.argv[1:]...)
	if len(p.init.ExtraEnv) > 0 {
		cmd.Env = append(os.Environ(), p.init.ExtraEnv...)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	panicSeen := make(chan bool, 1)
	relayed := make(chan struct{})
	go func() {
		defer close(relayed)
		panicSeen <- p.relayLog(stderr)
	}()
	exited := make(chan error, 1)
	c := newConn(stdout, stdin, p.handle)
	if p.textOnly {
		c.handle = refuseTextCall
	} else {
		c.arrive = p.arrive
	}
	c.abort = sync.OnceFunc(func() {
		_ = cmd.Process.Kill()
		_ = stdout.Close()
		_ = stdin.Close()
	})
	go func() {
		err := c.run()
		_ = stdin.Close()
		// Wait closes standard error, losing what is unread of why the
		// plugin ended. What it left running may hold that open.
		select {
		case <-relayed:
		case <-time.After(time.Second):
		}
		werr := cmd.Wait()
		// Initialization still holds p.mu when it needs the exit status.
		exited <- werr
		if !errors.Is(err, ErrStopped) || werr != nil {
			p.log.Warn("agent plugin stopped")
		}
		p.mu.Lock()
		settled := p.settled
		if p.closed {
			settled = nil
		}
		p.mu.Unlock()
		if settled != nil {
			// What it would have told is lost with it: a turn waiting on
			// it tries again now, which starts it again, rather than wait
			// for something else to.
			settled("")
		}
	}()
	start, cancel := context.WithTimeout(ctx, startTimeout)
	defer cancel()
	// Initialization holds the same lock as shutdown.
	defer context.AfterFunc(start, c.abort)()
	if p.textOnly {
		var reply apppb.TextProtocol
		err := c.call(start, "initialize", &apppb.TextProtocol{Protocol: textProtocol}, &reply)
		if err != nil || reply.Protocol != textProtocol {
			c.abort()
			return nil, errText
		}
		p.c, p.stdin = c, stdin
		return c, nil
	}
	var info apppb.PluginInfo
	if err := c.call(start, "initialize", &apppb.PluginInitialize{Protocol: Protocol, LegacyIds: p.init.LegacyIDs, Dir: p.init.Dir, Program: p.init.Program, Path: p.init.Path, Version: p.init.Version}, &info); err != nil {
		c.abort()
		// One that answered ends because it is stopped here: how says
		// nothing of the error.
		if connectionLost(err) {
			select {
			case cause := <-exited:
				err = errors.Join(err, cause)
				select {
				case panicked := <-panicSeen:
					if panicked {
						err = errors.Join(err, ErrStartupPanic)
					}
				case <-start.Done():
				}
			case <-start.Done():
			}
		}
		if start.Err() != nil {
			err = start.Err()
		}
		return nil, fmt.Errorf("%s: %w", p.name, err)
	}
	if info.GetProtocol() != Protocol {
		c.abort()
		return nil, fmt.Errorf("%s: protocol %d, not %d", p.name, info.GetProtocol(), Protocol)
	}
	p.c, p.stdin, p.info = c, stdin, &info
	// A plugin started again is told to report woken turns and to ask
	// about background tasks once more, as the first start was.
	if p.woke != nil && slices.Contains(info.GetCapabilities(), capWaker) {
		_ = c.call(start, "woken", &apppb.PluginEmpty{}, nil)
	}
	if p.tasked != nil && slices.Contains(info.GetCapabilities(), capPrune) {
		_ = c.call(start, "prune", &apppb.PluginEmpty{}, nil)
	}
	if settled := p.settled; settled != nil {
		if slices.Contains(info.GetCapabilities(), capSettles) {
			_ = c.call(start, "settles", &apppb.PluginEmpty{}, nil)
		}
		// A turn waiting on the plugin that stopped looks again, whether
		// or not this one reports what settles.
		go settled("")
	}
	return c, nil
}

// connectionLost says whether a call failed because the plugin stopped
// or its pipe broke, rather than by its answer.
func connectionLost(err error) bool {
	_, pipe := errors.AsType[*fs.PathError](err)
	return pipe || errors.Is(err, ErrStopped)
}

// BeginShutdown bounds outstanding calls before the Node waits for turns.
// Allow a native start (30s) and durable turn binding (5s) on detach.
func (p *Plugin) BeginShutdown() func() {
	return p.BeginShutdownWithin(40 * time.Second)
}

// BeginShutdownWithin lets an Exit bound shutdown without a detach window.
func (p *Plugin) BeginShutdownWithin(wait time.Duration) func() {
	timer := time.AfterFunc(wait, func() {
		p.mu.Lock()
		p.closed = true
		c := p.c
		p.mu.Unlock()
		if c != nil {
			c.abort()
		}
	})
	return func() { timer.Stop() }
}

// Close stops the plugin: it is told to by its standard input closing,
// and killed if it has not ended soon after.
func (p *Plugin) Close() {
	p.stop(false, stopWait)
}

// Detach asks the plugin to leave its sessions running for the next Node.
func (p *Plugin) Detach() {
	p.stop(true, stopWait)
}

func (p *Plugin) stop(detach bool, wait time.Duration) {
	p.mu.Lock()
	p.noteLost()
	p.closed = true
	c, stdin := p.c, p.stdin
	p.mu.Unlock()
	if c == nil {
		return
	}
	// Bound both sending detach and waiting for its reply, even if the
	// plugin has stopped reading its pipe or ignores cancellation.
	timer := time.AfterFunc(wait, c.abort)
	defer timer.Stop()
	if detach {
		_ = c.call(context.Background(), "detach", &apppb.PluginEmpty{}, nil)
	}
	_ = stdin.Close()
	<-c.done
}

// Lost is why the plugin first stopped with nobody having asked it to, even
// if it was started again since; nil if it never did. One that was asked to
// stop is lost only if it broke the protocol on its way out.
func (p *Plugin) Lost() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.noteLost()
	return p.lost
}

// noteLost is called with p.mu held.
func (p *Plugin) noteLost() {
	if p.c == nil || p.lost != nil {
		return
	}
	p.c.mu.Lock()
	err := p.c.err
	p.c.mu.Unlock()
	if p.closed && errors.Is(err, ErrStopped) {
		return
	}
	p.lost = err
}

func (p *Plugin) about() *apppb.PluginInfo {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.info
}

func (p *Plugin) call(ctx context.Context, method string, in, out proto.Message) error {
	c, err := p.conn(ctx)
	if err != nil {
		return err
	}
	return c.call(ctx, method, in, out)
}

// quick calls method where the Node gives no context, bounded.
func (p *Plugin) quick(method string, in, out proto.Message) error {
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	return p.call(ctx, method, in, out)
}

// UnknownCapabilities are those the plugin declares that no Node knows, as
// a misspelt one, which is ignored.
func (p *Plugin) UnknownCapabilities() []string {
	return slices.DeleteFunc(slices.Clone(p.about().GetCapabilities()), func(c string) bool {
		return slices.Contains(capabilities, c)
	})
}

// Declares says whether the plugin has the optional interface c.
func (p *Plugin) Declares(c reflect.Type) bool {
	return declares(p.about(), c)
}

func declares(info *apppb.PluginInfo, c reflect.Type) bool {
	has := func(name string) bool { return slices.Contains(info.GetCapabilities(), name) }
	switch c {
	case reflect.TypeFor[app.TerminalNamer]():
		return has(capTerminalTitle)
	case reflect.TypeFor[app.TerminalStreamer]():
		return has(capTerminalStream)
	case reflect.TypeFor[app.TerminalAgent]():
		return info.GetTerminalProgram() != ""
	case reflect.TypeFor[app.SessionModelSource]():
		return has(capSessionModels) && has(capModels) && has(capDiscoverModels)
	case reflect.TypeFor[app.ModelDiscoverer]():
		return has(capDiscoverModels)
	case reflect.TypeFor[app.PlanReader]():
		return has(capPlanLimits)
	case reflect.TypeFor[app.Modeled]():
		return has(capModels)
	case reflect.TypeFor[app.ModelCataloger]():
		return has(capModels) && has(capOwnProviders)
	case reflect.TypeFor[app.Commanded]():
		return has(capCommands)
	case reflect.TypeFor[app.Accounted]():
		return has(capAccount)
	case reflect.TypeFor[app.Restricting]():
		return has(capAccount) && has(capRestrict)
	case reflect.TypeFor[app.Steerer]():
		return has(capSteer)
	case reflect.TypeFor[app.Compactor]():
		return has(capCompact)
	case reflect.TypeFor[app.ModelIndependentCompactor]():
		return has(capCompact) && has(capCompactNoModel)
	case reflect.TypeFor[app.IdleCompactor]():
		return has(capCompact) && has(capIdleCompact) && has(capUsage) && has(capLinewise)
	case reflect.TypeFor[app.InstructedCompactor]():
		return has(capCompact) && has(capCompactGuide)
	case reflect.TypeFor[app.Metered]():
		return has(capUsage)
	case reflect.TypeFor[app.ContextWindowResolver]():
		return has(capContextWindows)
	case reflect.TypeFor[app.Linewise]():
		return has(capUsage) && has(capLinewise)
	case reflect.TypeFor[app.Reattacher]():
		return has(capReattach)
	case reflect.TypeFor[app.Receipting]():
		return has(capReattach) && has(capReceipts)
	case reflect.TypeFor[app.SubagentModeling]():
		return has(capSubagentModel)
	case reflect.TypeFor[app.SubagentTracking]():
		return has(capSubagentState)
	case reflect.TypeFor[app.Delegating]():
		return has(capSubagent)
	case reflect.TypeFor[app.BridgeInstructions]():
		return has(capEngine)
	case reflect.TypeFor[app.Engine]():
		return has(capEngine)
	case reflect.TypeFor[app.PermissionChanger]():
		return has(capPermit)
	case reflect.TypeFor[app.Installed]():
		return has(capInstall)
	case reflect.TypeFor[app.Shared]():
		return has(capShared)
	case reflect.TypeFor[app.Tasking]():
		return has(capTasking)
	case reflect.TypeFor[app.Waker]():
		return has(capWaker)
	case reflect.TypeFor[app.Dormancy]():
		return has(capDormant)
	case reflect.TypeFor[app.ArchiveStopper]():
		return has(capArchiveStop)
	case reflect.TypeFor[app.WakesChecker]():
		return has(capCheckWakes)
	case reflect.TypeFor[app.Pruner]():
		return has(capPrune)
	case reflect.TypeFor[app.CommandPortReporter]():
		return has(capRunning) && has(capCommandPorts)
	case reflect.TypeFor[app.CommandStopping]():
		return has(capCommandStop) && has(capRecord)
	case reflect.TypeFor[app.Recording]():
		return has(capRecord)
	case reflect.TypeFor[app.SignIner]():
		return has(capSignIn)
	case reflect.TypeFor[app.Resting]():
		return has(capResting)
	case reflect.TypeFor[app.Batching]():
		return true
	case reflect.TypeFor[app.Running]():
		return has(capRunning)
	case reflect.TypeFor[app.Stopping]():
		return has(capStops)
	case reflect.TypeFor[app.Settler]():
		return has(capSettles)
	case reflect.TypeFor[app.Holder]():
		return has(capHolds)
	case reflect.TypeFor[app.ClaudeMemory]():
		return has(capClaudeMemory)
	case reflect.TypeFor[app.Forking]():
		return has(capFork)
	case reflect.TypeFor[app.ForkChecker]():
		return has(capFork) && has(capForkPoints)
	case reflect.TypeFor[app.Resumable]():
		return info.GetResume() != ""
	case reflect.TypeFor[app.Interleaving]():
		return info.GetInlineFiles()
	case reflect.TypeFor[app.Provided]():
		return len(info.GetProviderDialects()) > 0 || info.GetClaudeAccount()
	case reflect.TypeFor[app.AgentAccounts]():
		return info.GetAgentAccounts() || has(capAgentAccounts)
	case reflect.TypeFor[app.AccountSwitcher]():
		return (info.GetAgentAccounts() || has(capAgentAccounts)) && (info.GetAgentAccountSwitch() || has(capAgentAccountSwitch))
	}
	return false
}

// withOut registers out for a call that reports to it, under the id
// returned, until done is called.
func (p *Plugin) withOut(out app.Output) (string, func()) {
	return p.withGatedOut(out, nil)
}

// opened is a call's output, with the gate a turn followed again on its
// receipt passes it through: one value, so that no output finds the one
// without the other.
type opened struct {
	out  app.Output
	gate *receiptGate
	// done: the call is over, and takes no more.
	done atomic.Bool
}

// withGatedOut registers out for a call that reports to it through gate,
// if any, under the id returned, until done is called.
func (p *Plugin) withGatedOut(out app.Output, gate *receiptGate) (string, func()) {
	id := strconv.FormatInt(p.nextOut.Add(1), 10)
	o := &opened{out: out, gate: gate}
	p.outs.Store(id, o)
	return id, func() {
		p.outs.Delete(id)
		o.done.Store(true)
	}
}

// served is a served turn as the plugin reaches it: where its events go,
// and where what it saw of its plan's limits is kept.
type served struct {
	send   func(*apppb.BridgeEvent) error
	limits func(context.Context, []*apppb.LimitWindow) error
}

// withBridge registers a served turn, under the id returned, until done is
// called.
func (p *Plugin) withBridge(s served) (string, func()) {
	id := strconv.FormatInt(p.nextOut.Add(1), 10)
	p.bridges.Store(id, s)
	return id, func() { p.bridges.Delete(id) }
}

func (p *Plugin) Turn(ctx context.Context, s app.SessionRef, prompt app.Prompt, out app.Output) error {
	id, done := p.withOut(out)
	defer done()
	c, err := p.conn(ctx)
	if err != nil {
		return errors.Join(app.ErrTransient, err)
	}
	var result apppb.PluginTurnResult
	var reply proto.Message
	if s.ResetEffort {
		reply = &result
	}
	err = c.call(ctx, "turn", &apppb.PluginTurn{Out: id, Session: sessionOut(s), Prompt: promptOut(prompt)}, reply)
	if err == nil && result.GetEffortReset() {
		app.ConfirmEffortReset(out)
	}
	// A lost RPC reply is still an uncertain submission.
	if !refusedBeforeSubmission(err) {
		out.Submitted()
	}
	return err
}

func (p *Plugin) Transcript(s app.SessionRef) app.Transcript {
	var got apppb.PluginTranscript
	if err := p.quick("transcript", sessionOut(s), &got); err != nil {
		p.log.Warn("agent plugin transcript", "cause", bridge.ParseCause(err.Error()).Class)
		return app.Transcript{Unavailable: true}
	}
	return transcriptIn(&got)
}

func (p *Plugin) Project(line []byte) ([]*apppb.Item, error) {
	got, err := p.readLine(line, true, nil)
	return got.Items, err
}

func (p *Plugin) History(ctx context.Context, limit int) ([]app.Past, error) {
	var got apppb.PluginHistory
	if err := p.call(ctx, "history", &apppb.PluginHistoryRequest{Limit: uint32(max(limit, 0))}, &got); err != nil {
		return nil, err
	}
	out := make([]app.Past, 0, len(got.GetSessions()))
	for _, s := range got.GetSessions() {
		out = append(out, pastIn(s))
	}
	return out, nil
}

func (p *Plugin) Permissions() []*apppb.PermissionLevel { return p.about().GetPermissions() }

func (p *Plugin) TerminalTitle(ctx context.Context, pid int, conversation string) (string, string) {
	var out apppb.PluginTerminalTitle
	if p.call(ctx, "terminal_title", &apppb.PluginTerminalTitleRequest{Pid: int64(pid), Conversation: conversation}, &out) != nil {
		return conversation, ""
	}
	return out.Conversation, out.Title
}

func (p *Plugin) TerminalProgram() string { return p.about().GetTerminalProgram() }

func (p *Plugin) TerminalPromptFlag() string { return p.about().GetTerminalPromptFlag() }

func (p *Plugin) TerminalResumeFlag() string { return p.about().GetTerminalResumeFlag() }

func (p *Plugin) Resume() string { return p.about().GetResume() }

func (p *Plugin) Interleaves() bool { return p.about().GetInlineFiles() }

func (p *Plugin) ProviderDialects() []string { return p.about().GetProviderDialects() }

func (p *Plugin) ClaudeAccount() bool { return p.about().GetClaudeAccount() }

func (p *Plugin) Models(ctx context.Context) ([]*apppb.Model, error) {
	catalog, err := p.ModelCatalog(ctx)
	if err != nil {
		return nil, err
	}
	return catalog.GetModels(), err
}

func (p *Plugin) ModelCatalog(ctx context.Context) (*apppb.PluginModels, error) {
	c, info, err := p.catalogConn(ctx, false)
	if err != nil {
		return nil, err
	}
	var got apppb.PluginModels
	if err := c.call(ctx, "models", &apppb.PluginEmpty{}, &got); err != nil {
		return nil, err
	}
	if !declares(info, reflect.TypeFor[app.ModelCataloger]()) {
		got.OwnProviders = nil
	}
	return &got, nil
}

func (p *Plugin) Commands(ctx context.Context) ([]*apppb.Command, error) {
	var got apppb.PluginCommands
	err := p.call(ctx, "commands", &apppb.PluginEmpty{}, &got)
	return got.GetCommands(), err
}

func (p *Plugin) Account(ctx context.Context) (*apppb.AgentAccount, *apppb.AgentRestrictions, error) {
	var got apppb.PluginAccount
	err := p.call(ctx, "account", &apppb.PluginEmpty{}, &got)
	return got.GetAccount(), got.GetRestrictions(), err
}

// RestrictsUses is declared by the plugins whose account may restrict uses.
func (p *Plugin) RestrictsUses() {}

func (p *Plugin) SupportsClaudeMemory() {}

func (p *Plugin) Forks() {}

func (p *Plugin) PrepareRewind(s app.SessionRef) error {
	return p.quick("prepare-rewind", sessionOut(s), nil)
}

func (p *Plugin) CheckFork(s app.SessionRef) error {
	return p.quick("check-fork", sessionOut(s), nil)
}

func (p *Plugin) StopResting(ctx context.Context) error {
	return p.call(ctx, "stop-resting", &apppb.PluginEmpty{}, nil)
}

func (p *Plugin) StopForArchive(ctx context.Context, session app.SessionRef) error {
	return p.call(ctx, "stop-for-archive", sessionOut(session), nil)
}

func (p *Plugin) CheckWakes(ctx context.Context, session app.SessionRef) error {
	return p.call(ctx, "check-wakes", sessionOut(session), nil)
}

func (p *Plugin) StopSession(ctx context.Context, s app.SessionRef) error {
	return p.call(ctx, "stop-session", sessionOut(s), nil)
}

func (p *Plugin) StartSession(ctx context.Context, s app.SessionRef) error {
	return p.call(ctx, "start-session", sessionOut(s), nil)
}

func (p *Plugin) SignIn(ctx context.Context, challenge func(app.SignInChallenge) error) (bool, string, error) {
	id := strconv.FormatInt(p.nextOut.Add(1), 10)
	p.signIns.Store(id, challenge)
	defer p.signIns.Delete(id)
	var got apppb.PluginSignInResult
	err := p.call(ctx, "sign-in", &apppb.PluginSignIn{Out: id}, &got)
	return got.GetSignedIn(), got.GetProblem(), err
}

func (p *Plugin) Steer(ctx context.Context, s app.SessionRef, prompt app.Prompt) error {
	err := p.call(ctx, "steer", &apppb.PluginSteer{Session: sessionOut(s), Prompt: promptOut(prompt)}, &apppb.PluginEmpty{})
	if err != nil && err != app.ErrNoTurn {
		return app.ErrSteerUnconfirmed
	}
	return err
}

func (*Plugin) CompactsWithoutChatModel() {}

func (p *Plugin) Compact(ctx context.Context, s app.SessionRef, out app.Output) error {
	return p.CompactWithInstructions(ctx, s, out, "")
}

func (p *Plugin) CompactWithInstructions(ctx context.Context, s app.SessionRef, out app.Output, instructions string) error {
	id, done := p.withOut(out)
	defer done()
	c, err := p.conn(ctx)
	if err != nil {
		return errors.Join(app.ErrTransient, err)
	}
	out.Submitted()
	return c.call(ctx, "compact", &apppb.PluginCompact{Instructions: instructions, Out: id, Session: sessionOut(s)}, nil)
}

func (p *Plugin) ExecutionReceipts() {}

func (p *Plugin) Reattach(ctx context.Context, s app.SessionRef, out app.Output) error {
	if s.Receipt == "" {
		id, done := p.withOut(out)
		defer done()
		return p.call(ctx, "reattach", &apppb.PluginReattach{Out: id, Session: sessionOut(s)}, nil)
	}
	gate := &receiptGate{want: s.Receipt}
	id, done := p.withGatedOut(out, gate)
	defer done()
	err := p.call(ctx, "reattach", &apppb.PluginReattach{Out: id, Session: sessionOut(s)}, nil)
	return gate.end(ctx, err)
}

func (p *Plugin) Subagent(ctx context.Context, s app.SessionRef, call string) ([]*apppb.Item, bool, error) {
	var got apppb.PluginSubagentResult
	err := p.call(ctx, "subagent", &apppb.PluginSubagentRequest{Session: sessionOut(s), Call: call}, &got)
	return got.GetItems(), got.GetOk(), err
}

func (p *Plugin) SubagentState(ctx context.Context, s app.SessionRef, call string) (apppb.SubagentState, error) {
	var got apppb.PluginSubagentResult
	err := p.call(ctx, "subagent", &apppb.PluginSubagentRequest{Session: sessionOut(s), Call: call, StateOnly: true}, &got)
	return got.GetState(), err
}

func (p *Plugin) CommandPorts(ctx context.Context, s app.SessionRef, tasks []string) ([]*apppb.CommandPort, error) {
	var got apppb.PluginCommandPorts
	err := p.call(ctx, "command-ports", &apppb.PluginCommandPortsRequest{Session: sessionOut(s), Tasks: tasks}, &got)
	return got.GetPorts(), err
}

func (p *Plugin) StopCommand(ctx context.Context, s app.SessionRef, task, run string) error {
	return p.call(ctx, "command-stop", &apppb.PluginStopCommand{Session: sessionOut(s), Task: task, Run: run}, nil)
}

func (p *Plugin) CommandOutput(ctx context.Context, s app.SessionRef, task string, at int64, max int) (app.Printed, bool, error) {
	var got apppb.PluginCommandOutput
	err := p.call(ctx, "command-output", &apppb.PluginCommandOutputRequest{Session: sessionOut(s), Task: task, At: at, Max: int32(min(max, 1<<30))}, &got)
	return app.Printed{Data: got.GetData(), At: got.GetAt(), Size: got.GetSize(), StopRun: got.GetStopRun()}, got.GetOk(), err
}

func (p *Plugin) Serve(ctx context.Context, caller app.BridgeCaller, pr *app.Provider, turn *apppb.BridgeTurn, send func(*apppb.BridgeEvent) error) error {
	id, done := p.withBridge(served{send, caller.Limits})
	defer done()
	return p.call(ctx, "serve", &apppb.PluginServe{Attest: caller.Attest, Out: id, Caller: caller.Node, GrantId: caller.GrantID, Session: caller.Session,
		Provider: providerOut(pr), Turn: turn}, nil)
}

func (p *Plugin) Release(ctx context.Context, session string, ended bool) error {
	return p.call(ctx, "release", &apppb.PluginRelease{Session: session, Ended: ended}, nil)
}

func (p *Plugin) SetPermission(ctx context.Context, s app.SessionRef) error {
	return p.call(ctx, "set-permission", sessionOut(s), nil)
}

func (p *Plugin) Installed() string {
	var got apppb.PluginInstalled
	if err := p.quick("installed", &apppb.PluginEmpty{}, &got); err != nil {
		p.log.Warn("agent plugin installed", "cause", bridge.ParseCause(err.Error()).Class)
		return ""
	}
	return got.GetInstalled()
}

func (p *Plugin) Elsewhere(ctx context.Context) ([]app.Outside, error) {
	var got apppb.PluginOutside
	if err := p.call(ctx, "elsewhere", &apppb.PluginEmpty{}, &got); err != nil {
		return nil, err
	}
	return outsideIn(&got), nil
}

func (p *Plugin) TakeOver(ctx context.Context, native string) error {
	return p.call(ctx, "take-over", &apppb.PluginTakeOver{Native: native}, nil)
}

func (p *Plugin) Live(ctx context.Context) (map[string]time.Time, error) {
	var got apppb.PluginLiveSessions
	if err := p.call(ctx, "live", &apppb.PluginEmpty{}, &got); err != nil {
		return nil, err
	}
	return liveIn(&got), nil
}

func (p *Plugin) Processes(ctx context.Context) (map[string]app.Process, error) {
	var got apppb.PluginProcesses
	if err := p.call(ctx, "processes", &apppb.PluginEmpty{}, &got); err != nil {
		return nil, err
	}
	out := make(map[string]app.Process, len(got.GetProcesses()))
	for _, r := range got.GetProcesses() {
		out[r.GetId()] = app.Process{Pid: int(r.GetPid()), Provider: r.GetProvider(), ProviderKnown: r.Provider != nil, Carries: r.GetCarries(), Tasks: r.GetTasks(), Wakes: r.GetWakes(),
			Wakeups: r.GetWakeups(), MoreWakeups: int(r.GetMoreWakeups()), WakeupsStale: r.GetWakeupsStale(), Idle: r.GetIdle()}
	}
	return out, nil
}

func (p *Plugin) Dormant(ctx context.Context, s app.SessionRef) bool {
	var got apppb.PluginDormant
	return p.call(ctx, "dormant", sessionOut(s), &got) == nil && got.GetDormant()
}

func (p *Plugin) Awake(s app.SessionRef) bool {
	var got apppb.PluginAwake
	if err := p.quick("awake", sessionOut(s), &got); err != nil {
		p.log.Warn("agent plugin awake", "cause", bridge.ParseCause(err.Error()).Class)
		return false
	}
	return got.GetAwake()
}

func (p *Plugin) FollowWoken(ctx context.Context, s app.SessionRef, out app.Output) error {
	id, done := p.withOut(out)
	defer done()
	return p.call(ctx, "follow-woken", &apppb.PluginFollowWoken{Out: id, Session: sessionOut(s)}, nil)
}

// Woken keeps woke and tells the plugin to report the sessions that begin
// a turn on their own; a plugin started again is told once more.
func (p *Plugin) Woken(woke func(id string)) {
	p.mu.Lock()
	p.woke = woke
	p.mu.Unlock()
	if err := p.quick("woken", &apppb.PluginEmpty{}, nil); err != nil {
		p.log.Warn("agent plugin woken", "cause", bridge.ParseCause(err.Error()).Class)
	}
}

func (p *Plugin) Held(ctx context.Context, s app.SessionRef) (bool, error) {
	var got apppb.PluginHolds
	if err := p.call(ctx, "holds", sessionOut(s), &got); err != nil {
		return false, err
	}
	return got.GetHolds(), nil
}

// Settles keeps settled and tells the plugin to report the sessions whose
// earlier work may have ended; a plugin started again is told once more.
func (p *Plugin) Settles(settled func(id string)) {
	p.mu.Lock()
	p.settled = settled
	p.mu.Unlock()
	if err := p.quick("settles", &apppb.PluginEmpty{}, nil); err != nil {
		p.log.Warn("agent plugin settles", "err", err)
	}
}

// PruneAround keeps tasked and tells the plugin to ask it which sessions
// have background tasks running; a plugin started again is told once more.
func (p *Plugin) PruneAround(tasked func(id string) (tasked, known bool)) {
	p.mu.Lock()
	p.tasked = tasked
	p.mu.Unlock()
	if err := p.quick("prune", &apppb.PluginEmpty{}, nil); err != nil {
		p.log.Warn("agent plugin prune", "cause", bridge.ParseCause(err.Error()).Class)
	}
}

func (p *Plugin) Ledger(ctx context.Context) ([]app.LedgerFile, error) {
	var got apppb.PluginLedger
	if err := p.call(ctx, "ledger", &apppb.PluginEmpty{}, &got); err != nil {
		return nil, err
	}
	out := make([]app.LedgerFile, 0, len(got.GetFiles()))
	for _, f := range got.GetFiles() {
		out = append(out, app.LedgerFile{Path: f.GetPath(), Native: f.GetNative(), Main: f.GetMain()})
	}
	return out, nil
}

func (p *Plugin) Meter() app.Meter { return &meter{p: p} }

func (p *Plugin) ContextWindows(ctx context.Context, entries []*apppb.PluginContextWindow) ([]int64, error) {
	var got apppb.PluginContextWindows
	err := p.call(ctx, capContextWindows, &apppb.PluginContextWindows{Entries: entries}, &got)
	return got.GetWindows(), err
}

func (*Plugin) SupportsIdleCompact() {}

// MetersLinewise is declared by "usage-linewise".
func (p *Plugin) MetersLinewise() {}

// meter reads a ledger file through the plugin, keeping what each line
// leaves here: the plugin keeps nothing between lines.
type meter struct {
	p     *Plugin
	state []byte
}

func (m *meter) Line(line []byte) []app.Usage {
	got, err := m.p.readLine(line, false, m)
	if err != nil {
		m.p.log.Warn("agent plugin meter", "cause", bridge.ParseCause(err.Error()).Class)
	}
	return got.Used
}

func (m *meter) State() []byte { return slices.Clone(m.state) }

func (m *meter) Resume(state []byte) error {
	m.state = slices.Clone(state)
	return nil
}

// handle answers what the plugin calls: what a turn or served turn
// reports.
func (p *Plugin) handle(ctx context.Context, method string, params json.RawMessage) (proto.Message, error) {
	switch method {
	case "woke":
		var in apppb.PluginWoke
		if err := decode(params, &in); err != nil {
			return nil, err
		}
		p.mu.Lock()
		woke := p.woke
		p.mu.Unlock()
		if woke != nil {
			woke(in.GetId())
		}
		return &apppb.PluginEmpty{}, nil
	case "settled":
		var in apppb.PluginSettled
		if err := decode(params, &in); err != nil {
			return nil, err
		}
		p.mu.Lock()
		settled := p.settled
		p.mu.Unlock()
		if settled != nil {
			settled(in.GetId())
		}
		return &apppb.PluginEmpty{}, nil
	case "prune/tasked":
		var in apppb.PluginPruneQuery
		if err := decode(params, &in); err != nil {
			return nil, err
		}
		p.mu.Lock()
		tasked := p.tasked
		p.mu.Unlock()
		if tasked == nil {
			return &apppb.PluginTasked{}, nil
		}
		yes, known := tasked(in.GetId())
		return &apppb.PluginTasked{Tasked: yes, Known: known}, nil
	case "output/sign-in":
		var in apppb.PluginSignInChallenge
		if err := decode(params, &in); err != nil {
			return nil, err
		}
		v, ok := p.signIns.Load(in.GetOut())
		if !ok {
			return nil, fmt.Errorf("agentplugin: no sign-in open as %q", in.GetOut())
		}
		ch := app.SignInChallenge{URL: in.GetUrl(), Code: in.GetCode()}
		if in.GetExpiresMs() > 0 {
			ch.Expires = time.UnixMilli(in.GetExpiresMs())
		}
		return nil, v.(func(app.SignInChallenge) error)(ch)
	case "output/account-sign-in":
		var in apppb.PluginSignInChallenge
		if err := decode(params, &in); err != nil {
			return nil, err
		}
		v, ok := p.accountSignIns.Load(in.GetOut())
		if !ok {
			return nil, fmt.Errorf("agentplugin: no account sign-in open as %q", in.GetOut())
		}
		ch := app.SignInChallenge{URL: in.GetUrl(), Code: in.GetCode()}
		if in.GetExpiresMs() > 0 {
			ch.Expires = time.UnixMilli(in.GetExpiresMs())
		}
		code, err := v.(func(context.Context, app.SignInChallenge) (string, error))(ctx, ch)
		if err != nil {
			return nil, err
		}
		return &apppb.PluginSignInCode{Code: code}, nil
	case "output/bridge":
		var in apppb.PluginBridgeEvent
		if err := decode(params, &in); err != nil {
			return nil, err
		}
		v, ok := p.bridges.Load(in.GetOut())
		if !ok {
			return nil, fmt.Errorf("agentplugin: no served turn open as %q", in.GetOut())
		}
		return nil, v.(served).send(in.GetEvent())
	case "output/bridge-limits":
		var in apppb.PluginLimits
		if err := decode(params, &in); err != nil {
			return nil, err
		}
		v, ok := p.bridges.Load(in.GetOut())
		if !ok || v.(served).limits == nil {
			return nil, fmt.Errorf("agentplugin: no limits for %q", in.GetOut())
		}
		return nil, v.(served).limits(ctx, in.GetWindows())
	case "output/terminal":
		var in apppb.PluginTerminalOutput
		if err := decode(params, &in); err != nil {
			return nil, err
		}
		cols, rows := in.GetCols(), in.GetRows()
		if len(in.GetData()) > app.MaxTerminalOutput ||
			len(in.GetShell()) > app.MaxTerminalShellName ||
			len(in.GetReason()) > app.MaxTerminalReason ||
			cols > app.MaxTerminalDimension ||
			rows > app.MaxTerminalDimension ||
			(cols == 0) != (rows == 0) {
			return nil, errors.New("agentplugin: terminal output exceeds limit")
		}
		v, ok := p.terminals.Load(in.GetOut())
		if !ok {
			return nil, fmt.Errorf("agentplugin: no terminal open as %q", in.GetOut())
		}
		return &apppb.PluginEmpty{}, v.(*pluginTerminal).deliver(&in)
	}
	return nil, fmt.Errorf("%w: %s", errNotFound, method)
}

// output answers what a plugin reports to o, the call open under the id it
// gave as it arrived.
func (p *Plugin) output(ctx context.Context, o *opened, method string, params json.RawMessage) (proto.Message, error) {
	if o.done.Load() {
		return nil, errors.New("agentplugin: the call is over")
	}
	out, gate := o.out, o.gate
	if method == "output/receipt" {
		var in apppb.PluginReceipt
		if err := decode(params, &in); err != nil {
			return nil, err
		}
		return nil, p.receipt(in.GetReceipt(), out, gate)
	}
	if err := gate.admit(); err != nil {
		return nil, err
	}
	switch method {
	case "output/live":
		var in apppb.PluginLive
		if err := decode(params, &in); err != nil {
			return nil, err
		}
		return nil, out.Live(app.Live{Item: in.GetItem(), Replaces: in.GetReplaces()})
	case "output/ask":
		var in apppb.PluginAsk
		if err := decode(params, &in); err != nil {
			return nil, err
		}
		got, err := out.Ask(ctx, in.GetRequest())
		return &apppb.PluginAnswer{Option: got.Option, Message: got.Message, Answers: got.Answers}, err
	case "output/bind", "output/bind-turn":
		var in apppb.PluginBind
		if err := decode(params, &in); err != nil {
			return nil, err
		}
		if method == "output/bind-turn" {
			if binder, ok := out.(app.NativeTurnBinder); ok {
				return nil, binder.BindTurn(in.GetNative())
			}
			return nil, nil
		}
		if in.GetPreserveHistory() && in.GetRollback() {
			return nil, errors.New("agentplugin: invalid bind flags")
		}
		if in.GetRollback() {
			if binder, ok := out.(app.HandoffBinder); ok {
				return nil, binder.RollbackHandoff(in.GetNative())
			}
			return nil, errors.New("agentplugin: rollback unsupported")
		}
		if in.GetPreserveHistory() {
			if binder, ok := out.(app.HandoffBinder); ok {
				return nil, binder.BindHandoff(in.GetNative())
			}
		}
		return nil, out.Bind(in.GetNative())
	case "output/applied":
		return nil, out.Applied()
	case "output/alive":
		out.Alive()
		return nil, nil
	case "output/moved":
		var in apppb.PluginMoved
		if err := decode(params, &in); err != nil {
			return nil, err
		}
		return nil, out.Moved(in.GetLevel())
	case "output/commands":
		var in apppb.PluginOutCommands
		if err := decode(params, &in); err != nil {
			return nil, err
		}
		return nil, out.Commands(in.GetCommands())
	case "output/account":
		var in apppb.PluginOutAccount
		if err := decode(params, &in); err != nil {
			return nil, err
		}
		return nil, out.Account(in.GetAccount(), in.GetRestrictions())
	case "output/limits":
		var in apppb.PluginLimits
		if err := decode(params, &in); err != nil {
			return nil, err
		}
		return nil, out.Limits(in.GetWindows())
	case "output/call":
		var in apppb.PluginCall
		if err := decode(params, &in); err != nil {
			return nil, err
		}
		text, err := out.Call(app.WithCall(ctx, in.GetCall()), in.GetTool(), json.RawMessage(in.GetArgs()))
		return &apppb.PluginCallResult{Text: text}, err
	}
	return nil, fmt.Errorf("%w: %s", errNotFound, method)
}

func (p *Plugin) BridgeGlobalInstructions() bool { return p.about().GetBridgeGlobalInstructions() }

func (p *Plugin) SubagentModel(ctx context.Context, s app.SessionRef, call string) (string, error) {
	var got apppb.PluginSubagentResult
	err := p.call(ctx, "subagent", &apppb.PluginSubagentRequest{Session: sessionOut(s), Call: call, ModelOnly: true}, &got)
	if len(got.GetModel()) > 256 {
		return "", fmt.Errorf("subagent model exceeds 256 bytes")
	}
	return got.GetModel(), err
}

// PlanLimits asks for what the plugin reads anew of its agent's plan;
// the Node checks the windows before keeping them.
func (p *Plugin) PlanLimits(ctx context.Context, afterTurn bool) ([]*apppb.LimitWindow, error) {
	var got apppb.PluginLimits
	if err := p.call(ctx, "plan-limits", &apppb.PluginPlanRead{AfterTurn: afterTurn}, &got); err != nil {
		return nil, err
	}
	if got.GetLaterMs() > 0 {
		// The Node bounds the wait; bounded here first, so no count of
		// milliseconds overflows it.
		return nil, &app.PlanLater{After: time.Duration(min(got.GetLaterMs(), time.Hour.Milliseconds())) * time.Millisecond}
	}
	return got.GetWindows(), nil
}

func (p *Plugin) DiscoverModels(ctx context.Context) error {
	return p.call(ctx, "discoverModels", &apppb.PluginEmpty{}, &apppb.PluginEmpty{})
}

// Initialization holds mu across RPCs. A catalog read may expire before
// it can even look up the connection and its capabilities.
func (p *Plugin) catalogConn(ctx context.Context, account bool) (*conn, *apppb.PluginInfo, error) {
	for !p.mu.TryLock() {
		select {
		case <-ctx.Done():
			return nil, nil, context.Cause(ctx)
		case <-time.After(10 * time.Millisecond):
		}
	}
	defer p.mu.Unlock()
	if ctx.Err() != nil {
		return nil, nil, context.Cause(ctx)
	}
	// Passive reads must not restart a stopped plugin.
	if account || declares(p.info, reflect.TypeFor[app.SessionModelSource]()) {
		if p.closed || p.c == nil || p.c.stopped() {
			return nil, nil, ErrStopped
		}
		return p.c, p.info, nil
	}
	c, err := p.connLocked(ctx)
	return c, p.info, err
}

func (p *Plugin) AccountModels(ctx context.Context, providerID string) ([]*apppb.Model, error) {
	c, _, err := p.catalogConn(ctx, true)
	if err != nil {
		return nil, err
	}
	var got apppb.PluginModels
	err = c.call(ctx, "account-models", &apppb.PluginAccountRef{Provider: providerID}, &got)
	return got.GetModels(), err
}

func (p *Plugin) AgentAccounts() bool {
	info := p.about()
	return info.GetAgentAccounts() || slices.Contains(info.GetCapabilities(), capAgentAccounts)
}

func (p *Plugin) AccountPlanLimits(ctx context.Context, pr *app.Provider, afterTurn bool) ([]*apppb.LimitWindow, error) {
	var got apppb.PluginLimits
	if err := p.call(ctx, "plan-limits", &apppb.PluginPlanRead{AfterTurn: afterTurn, Provider: providerOut(pr)}, &got); err != nil {
		return nil, err
	}
	if got.GetLaterMs() > 0 {
		return nil, &app.PlanLater{After: time.Duration(min(got.GetLaterMs(), time.Hour.Milliseconds())) * time.Millisecond}
	}
	return got.GetWindows(), nil
}

func (p *Plugin) AccountProbe(ctx context.Context, providerID string, discover bool) (*apppb.PluginAccountProbeResult, error) {
	var got apppb.PluginAccountProbeResult
	err := p.call(ctx, "account-probe", &apppb.PluginAccountProbe{Provider: providerID, Discover: discover}, &got)
	return &got, err
}

func (p *Plugin) AccountSignIn(ctx context.Context, providerID, expectedEmail string, challenge func(context.Context, app.SignInChallenge) (string, error)) (*apppb.PluginAccountSignInResult, error) {
	id := strconv.FormatInt(p.nextOut.Add(1), 10)
	p.accountSignIns.Store(id, challenge)
	defer p.accountSignIns.Delete(id)
	var got apppb.PluginAccountSignInResult
	err := p.call(ctx, "account-sign-in", &apppb.PluginAccountSignIn{Out: id, Provider: providerID, ExpectedEmail: expectedEmail}, &got)
	return &got, err
}

func (p *Plugin) AccountDelete(ctx context.Context, providerID string) error {
	return p.call(ctx, "account-delete", &apppb.PluginAccountRef{Provider: providerID}, &apppb.PluginEmpty{})
}

func (p *Plugin) AccountSwitchSupported() bool {
	info := p.about()
	return p.AgentAccounts() && (info.GetAgentAccountSwitch() || slices.Contains(info.GetCapabilities(), capAgentAccountSwitch))
}

func (p *Plugin) AccountTransfer(ctx context.Context, native, fromProvider, toProvider string) error {
	return p.call(ctx, "account-transfer", &apppb.PluginAccountTransfer{
		Native:       native,
		FromProvider: fromProvider,
		ToProvider:   toProvider,
	}, &apppb.PluginEmpty{})
}

func (p *Plugin) AccountTransferFinish(ctx context.Context, native, fromProvider, toProvider string, commit bool) error {
	return p.call(ctx, "account-transfer-finish", &apppb.PluginAccountTransferFinish{
		Native:       native,
		FromProvider: fromProvider,
		ToProvider:   toProvider,
		Commit:       commit,
	}, &apppb.PluginEmpty{})
}
