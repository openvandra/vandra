package claude

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/internal/agentprocess"
	"github.com/openvandra/vandra/internal/apppb"
)

const (
	// maxFrame bounds one line from Claude Code that is read; a longer one,
	// such as a tool result with large images, is skipped, and its items
	// come from the transcript instead.
	maxFrame = 16 << 20
	// frameQueue bounds frames read ahead of the turn consuming them.
	frameQueue = 256
	// maxControl bounds our outstanding control requests.
	maxControl = 4
	// initTimeout bounds waiting for the reply to initialize: signed in
	// with a token from the environment, Claude Code asks its servers
	// first, for up to 30 seconds while the network stalls.
	initTimeout = time.Minute
	// exitGrace bounds waiting for an exit status and the last of stderr
	// once stdout ends.
	exitGrace = time.Second
	// termGrace bounds waiting for Claude Code to stop before killing its tree.
	termGrace = 2 * time.Second
	// closeGrace bounds waiting for one at rest to end by itself.
	closeGrace = 2 * time.Second
)

// writeTimeout bounds Claude Code taking one frame of input: one that
// takes none for that long is wedged.
var writeTimeout = 10 * time.Second

// heldOutput bounds the output of a turn its holder keeps; zero is the
// holder's own bound.
var heldOutput int

var errExited = errors.New("claude: process exited")

// frame is one line from Claude Code, decoded only as far as routing needs.
type frame struct {
	Type      string          `json:"type"`
	Limits    json.RawMessage `json:"rate_limit_info"`
	Subtype   string          `json:"subtype"`
	UUID      string          `json:"uuid"`
	SessionID string          `json:"session_id"`
	Parent    *string         `json:"parent_tool_use_id"`
	RequestID string          `json:"request_id"`
	Request   json.RawMessage `json:"request"`
	Response  json.RawMessage `json:"response"`
	Event     json.RawMessage `json:"event"`
	Message   json.RawMessage `json:"message"`
	IsError   bool            `json:"is_error"`
	Synthetic bool            `json:"isSynthetic"`
	Result    string          `json:"result"`
	Reason    string          `json:"terminal_reason"`
	Mode      string          `json:"permissionMode"`
	Commands  json.RawMessage `json:"commands"`
	// Errors explains a failed result; raw so that an unexpected shape
	// cannot hide the frame that ends the turn.
	Errors json.RawMessage `json:"errors"`
	// Turns is how many times a result's turn asked the model; nil
	// where Claude Code does not say.
	Turns *int `json:"num_turns"`
	// ModelUsage is a result's, by model.
	ModelUsage map[string]struct {
		ContextWindow int64 `json:"contextWindow"`
	} `json:"modelUsage"`
	// Status is what a status frame says Claude Code is doing, null when
	// nothing more; absent from other frames.
	Status *string `json:"status"`
	// Attempt, MaxRetries, RetryDelayMs, ErrorStatus and RetryError are an
	// api_retry frame's: Claude Code retrying a failed request.
	Attempt      uint32          `json:"attempt"`
	MaxRetries   uint32          `json:"max_retries"`
	RetryDelayMs int64           `json:"retry_delay_ms"`
	ErrorStatus  *uint32         `json:"error_status"`
	RetryError   json.RawMessage `json:"error"`
	// A replay or command completion identifies the input Claude Code took.
	IsReplay    bool   `json:"isReplay"`
	CommandUUID string `json:"command_uuid"`
	State       string `json:"state"`
	// steered is the user's message given to the running turn, passed to
	// it by the Node rather than read from Claude Code.
	steered *apppb.Item
}

type controlReply struct {
	Subtype   string `json:"subtype"`
	RequestID string `json:"request_id"`
	Error     string `json:"error"`
	// Response is what a successful request answered.
	Response json.RawMessage `json:"response"`
}

// process is one Claude Code, run by a holder so that it can outlive the
// Node. Frames other than replies to our control requests go to the turn
// that is listening, if any; with none listening, those of a turn Claude
// Code began on its own are held for the turn that follows it, and
// command changes are kept.
type process struct {
	h    *agentprocess.Held
	done chan struct{} // closed when stdout ends
	err  error         // why, set before done closes
	// heard is when Claude Code last wrote a line, or the process was
	// started or taken on, in Unix nanoseconds.
	heard atomic.Int64
	// caughtUp is closed once the output its holder replayed has been
	// read, and what it began meanwhile is held for the turn following;
	// or once its output ends.
	caughtUp chan struct{}
	// replayUnknown says its holder did not say how much it replays, so
	// that only time tells it has.
	replayUnknown bool
	// inherited says an earlier Node started it: what it may carry is
	// never ended on a turn's failure.
	inherited bool
	// inTurn says its output, as read so far, is in a turn: work begun
	// and its result not yet written. outstanding says a turn on it was
	// given up by its follower while inTurn, and has not ended since: it
	// is neither at rest nor done with its work. Both under mu.
	inTurn, outstanding bool
	// recovered is what its holder kept of a turn an earlier Node left
	// running, until that turn is followed again; under mu.
	recovered *sent

	mu           sync.Mutex
	sink         *listener
	commandsLive liveCommands
	// tasks says Claude Code last listed background tasks of the
	// session's at work.
	tasks bool
	// taskGrace lasts until settled after either source reported work.
	taskGrace bool
	wakeups   wakeups
	// idle holds frames read while no turn listened, from the first of a
	// turn Claude Code began on its own; woke is told as it begins.
	idle  []frame
	awake bool
	woke  func()
	// woken says the turn the holder's logs start with is one Claude Code
	// began on its own, which has no prompt.
	woken bool
	// session is the Node's id of the session it runs; resting says it is
	// between turns, for the next Node to take on as it is.
	session string
	resting bool
	replies map[string]chan controlReply
	// mode is the permission mode Claude Code runs in, as far as we know;
	// pending one being switched to.
	mode, pending string
	// model, effort, provider, memory and skillDirs are the ones it was started with.
	model, effort, provider, memory string
	idleCompact                     bool
	idleThreshold                   int64
	window                          int64
	skillDirs                       []string
	environment, identity           string
	// native is Claude Code's session it runs, as started or moved on to;
	// empty when the holder did not record it.
	native string
	// installed is the program it runs, as Installed named it.
	installed string
	// init is what it answered to initialize.
	init            json.RawMessage
	account         *apppb.AgentAccount
	accountReported bool
	// commands is the command list it gave last, and nativeCommands that
	// list as it gave it.
	commands       []*apppb.Command
	nativeCommands json.RawMessage
	// commandsChanged keeps a change read ahead of start from being overwritten.
	commandsChanged bool
	mcp             mcpServer
}

// kept is what the holder keeps of a process for the next Node.
type kept struct {
	Identity    string          `json:"identity,omitempty"`
	Environment string          `json:"environment,omitempty"`
	Mode        string          `json:"mode"`
	Model       string          `json:"model,omitempty"`
	Memory      string          `json:"claude_auto_memory,omitempty"`
	IdleCompact bool            `json:"idle_compact,omitempty"`
	Threshold   int64           `json:"idle_compact_threshold,omitempty"`
	Window      int64           `json:"native_window,omitempty"`
	SkillDirs   []string        `json:"skill_dirs,omitempty"`
	Effort      string          `json:"effort,omitempty"`
	Provider    string          `json:"provider,omitempty"`
	Init        json.RawMessage `json:"init,omitempty"`
	Commands    json.RawMessage `json:"commands,omitempty"`
	Tools       []app.Tool      `json:"tools,omitempty"`
	ToolsKey    string          `json:"tools_key,omitempty"`
	Woken       bool            `json:"woken,omitempty"`
	Session     string          `json:"session,omitempty"`
	Native      string          `json:"native,omitempty"`
	Resting     bool            `json:"resting,omitempty"`
	Tasks       bool            `json:"tasks,omitempty"`
	// Installed is the program it runs, as Installed named it.
	Installed string `json:"installed,omitempty"`
	// Wakeups is what it was known to have scheduled at rest: what changed
	// since is in the output the holder replays.
	Wakeups *keptWakeups `json:"wakeups,omitempty"`
}

type listener struct {
	frames chan frame
	stop   chan struct{}
	// steers says the turn listening takes the user's words as it runs:
	// set once its own prompt is sent.
	steers bool
	// sending counts frames being passed to it.
	sending sync.WaitGroup
}

// start runs Claude Code under a holder serving on socket; holder is the
// command that runs one, or nil for one within this process.
// start runs Claude Code with Vandra's MCP server offering tools; an
// engine's are the requester's own, always loaded and always allowed.
func start(ctx context.Context, holder []string, socket, name string, args, env []string, dir string, tools []app.Tool, engine bool) (*process, error) {
	// A new process answers for no execution an earlier one had.
	if err := agentprocess.ClearReceipt(socket); err != nil {
		return nil, fmt.Errorf("claude: start: %w", err)
	}
	// exec sets PWD to Dir only for an environment it builds itself; keep
	// that, so that nothing started there sees the Node's directory.
	h, err := agentprocess.Hold(ctx, holder, agentprocess.Spec{
		DiscardStderr: engine, Socket: socket, Name: name, Args: args, Env: append(env, "PWD="+dir), Dir: dir, WriteTimeout: writeTimeout, MaxOutput: heldOutput,
	})
	if err != nil {
		return nil, fmt.Errorf("claude: start: %w", err)
	}
	return initializeProcess(ctx, h, tools, engine)
}

func initializeProcess(ctx context.Context, h *agentprocess.Held, tools []app.Tool, engine bool) (*process, error) {
	p := newProcess(h)
	p.mcp.tools, p.mcp.key, p.mcp.engine = copyTools(tools), toolsKey(tools), engine
	go p.read(h.Output())
	request := map[string]any{"subtype": "initialize", "hooks": nil}
	if !engine {
		request["hooks"] = map[string]any{"Stop": []any{map[string]any{"hookCallbackIds": []string{stopHook}, "timeout": hookTimeout}}}
	}
	if len(tools) != 0 {
		request["sdkMcpServers"] = []string{"vandra"}
		config := map[string]any{"timeout": (2 * time.Hour).Milliseconds(), "disableAutoBackground": true}
		if engine {
			allowed := make([]any, 0, len(tools))
			for _, t := range tools {
				allowed = append(allowed, map[string]any{"name": t.Name, "permission_policy": "always_allow"})
			}
			config["tools"] = allowed
		}
		request["sdkMcpServerConfigs"] = map[string]any{"vandra": config}
	}
	r, err := p.controlWithin(ctx, initTimeout, request)
	if err != nil {
		p.kill()
		return nil, fmt.Errorf("claude: initialize: %w", err)
	}
	p.init = r.Response
	var init struct {
		Commands json.RawMessage `json:"commands"`
		Account  *nativeAccount  `json:"account"`
	}
	_ = json.Unmarshal(p.init, &init)
	p.account = account(init.Account)
	p.initWakeups()
	p.mu.Lock()
	// Initialization can succeed but binding or publishing commands can
	// fail before the first input. No turn has started on this process yet.
	p.resting = true
	if !p.commandsChanged {
		p.commands, p.nativeCommands = decodeCommands(init.Commands), init.Commands
	}
	p.mu.Unlock()
	return p, nil
}

func newProcess(h *agentprocess.Held) *process {
	p := &process{
		h: h, done: make(chan struct{}), caughtUp: make(chan struct{}), replies: map[string]chan controlReply{},
		mcp: mcpServer{calls: map[string]*mcpCall{}, replies: make(chan mcpResponse, frameQueue)},
	}
	p.heard.Store(time.Now().UnixNano())
	return p
}

// countingReader counts the bytes read through it.
type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(b []byte) (int, error) {
	n, err := c.r.Read(b)
	c.n += int64(n)
	return n, err
}

// caughtUpNow says whether caughtUp is closed.
func (p *process) caughtUpNow() bool {
	select {
	case <-p.caughtUp:
		return true
	default:
		return false
	}
}

// quietFor says how long Claude Code has written nothing.
func (p *process) quietFor() time.Duration {
	return time.Since(time.Unix(0, p.heard.Load()))
}

// adopt takes on the process an earlier Node left with its holder.
func adopt(h *agentprocess.Held) *process {
	p := newProcess(h)
	var k kept
	_ = json.Unmarshal(h.Tag, &k)
	p.memory = k.Memory
	p.idleCompact = k.IdleCompact
	p.idleThreshold, p.window = k.Threshold, k.Window
	p.skillDirs = slices.Clone(k.SkillDirs)
	p.mode, p.model, p.effort, p.provider, p.init = k.Mode, k.Model, k.Effort, k.Provider, k.Init
	p.installed = k.Installed
	p.environment, p.identity = k.Environment, k.Identity
	p.commands, p.nativeCommands = decodeCommands(k.Commands), k.Commands
	p.mcp.tools, p.mcp.key = k.Tools, k.ToolsKey
	p.woken, p.session, p.resting, p.native, p.tasks = k.Woken, k.Session, k.Resting, k.Native, k.Tasks
	p.wakeups = k.Wakeups.wakeups()
	p.replayUnknown = h.Replay < 0
	p.inherited = true
	var init struct {
		Account *nativeAccount `json:"account"`
	}
	_ = json.Unmarshal(p.init, &init)
	p.account = account(init.Account)
	return p
}

// keep leaves with the holder what the next Node needs to take p on.
func (p *process) keep() {
	p.mu.Lock()
	b, err := json.Marshal(kept{Identity: p.identity, Environment: p.environment, Mode: p.mode, Model: p.model, Effort: p.effort, Memory: p.memory, IdleCompact: p.idleCompact, Threshold: p.idleThreshold, Window: p.window, SkillDirs: p.skillDirs, Provider: p.provider, Init: p.init, Commands: p.nativeCommands, Tools: p.mcp.tools, ToolsKey: p.mcp.key, Woken: p.woken, Session: p.session, Native: p.native, Resting: p.resting, Tasks: p.tasks, Installed: p.installed, Wakeups: p.wakeups.keep()})
	p.mu.Unlock()
	if err == nil {
		_ = p.h.SetTag(b)
	}
}

func (p *process) read(out io.Reader) {
	go p.writeMCPResponses()
	counted := &countingReader{r: out}
	r := bufio.NewReaderSize(counted, 64<<10)
	caughtUp := sync.OnceFunc(func() { close(p.caughtUp) })
	defer caughtUp()
	var err error
	for {
		// The frames taken so far include all the holder replayed; where
		// it did not say how much, only its end tells.
		if p.h.Replay >= 0 && counted.n-int64(r.Buffered()) >= int64(p.h.Replay) {
			caughtUp()
		}
		var line []byte
		line, err = readFrame(r)
		if err == nil || errors.Is(err, errLongFrame) {
			p.heard.Store(time.Now().UnixNano())
		}
		if errors.Is(err, errLongFrame) {
			p.setLiveCommands(liveCommands{})
			continue
		}
		if err != nil {
			break
		}
		var f frame
		if json.Unmarshal(line, &f) != nil {
			continue
		}
		if f.Type == "system" && f.Subtype == "background_tasks_changed" {
			if some, ok := liveTasks(line); ok {
				p.setTasks(some)
			}
			// A holder may replay old snapshots. Only a live one authorizes control.
			if p.caughtUpNow() {
				p.setLiveCommands(decodeLiveCommands(line))
			}
			continue
		}
		if f.Type == "control_response" {
			p.reply(f.Response)
			continue
		}
		if p.mcpFrame(f, line) || p.hookFrame(f) {
			continue
		}
		if f.Type == "assistant" {
			if tools := schedules(f.Message); tools.any() {
				p.scheduling(tools)
			}
		}
		// A turn's result is taken as ending it only once routed, below,
		// so that no turn taking the process meanwhile is given it.
		ends := (f.Parent == nil || *f.Parent == "") && f.Type == "result"
		if (f.Parent == nil || *f.Parent == "") && beginsWork(f) {
			p.mu.Lock()
			p.inTurn = true
			p.mu.Unlock()
		}
		changed := f.Type == "system" && f.Subtype == "commands_changed"
		p.mu.Lock()
		if changed {
			p.commands, p.nativeCommands = decodeCommands(f.Commands), f.Commands
			p.commandsChanged = true
		}
		sink := p.sink
		var woke func()
		if sink != nil {
			sink.sending.Add(1)
		} else {
			woke = p.holdLocked(f)
		}
		p.mu.Unlock()
		if changed {
			p.keep()
		}
		if sink != nil {
			select {
			case sink.frames <- f:
			case <-sink.stop:
				p.mu.Lock()
				woke = p.holdLocked(f)
				p.mu.Unlock()
			}
			sink.sending.Done()
		}
		if woke != nil {
			woke()
		}
		if ends {
			p.ended()
		}
	}
	var exit agentprocess.Exit
	var lost error
	select {
	case <-p.h.Done():
		exit, lost = p.h.Exit()
	case <-time.After(exitGrace):
	}
	if errors.Is(err, io.EOF) {
		err = errExited
	}
	p.err = explain(err, exit, lost)
	close(p.done)
	p.cancelMCPCalls()
}

// explain adds how Claude Code ended and what it said on its way out.
func explain(err error, exit agentprocess.Exit, lost error) error {
	switch {
	case lost != nil:
		// The holder may still run it: the Node follows it again.
		err = fmt.Errorf("%w (%v): %w", err, lost, app.ErrLostTrack)
	case exit.Status != "":
		err = fmt.Errorf("%w (%s)", err, exit.Status)
	}
	if said := last(exit.Stderr, maxError); said != "" {
		err = fmt.Errorf("%w: %s", err, said)
	}
	return err
}

// last is the end of s, at most n bytes, without splitting a character.
func last(s string, n int) string {
	if len(s) <= n {
		return s
	}
	i := len(s) - n
	for i < len(s) && s[i]&0xc0 == 0x80 {
		i++
	}
	return s[i:]
}

// errLongFrame is a line over maxFrame, which was read past.
var errLongFrame = errors.New("claude: frame too long")

func readFrame(r *bufio.Reader) ([]byte, error) {
	var line []byte
	long := false
	for {
		chunk, err := r.ReadSlice('\n')
		if long || len(line)+len(chunk) > maxFrame {
			long, line = true, nil
			if err == nil {
				return nil, errLongFrame
			}
			if !errors.Is(err, bufio.ErrBufferFull) {
				return nil, err
			}
			continue
		}
		line = append(line, chunk...)
		if err == nil {
			return line, nil
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return nil, err
		}
	}
}

func (p *process) reply(raw json.RawMessage) {
	var r controlReply
	if json.Unmarshal(raw, &r) != nil {
		return
	}
	p.mu.Lock()
	ch := p.replies[r.RequestID]
	delete(p.replies, r.RequestID)
	p.mu.Unlock()
	if ch != nil {
		ch <- r
	}
}

// currentCommands is the command list Claude Code last gave.
func (p *process) currentCommands() []*apppb.Command {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.commands
}

// listen returns the current commands and the frames held and to come
// until the returned function is called, which holds again those not
// taken; owed is how many turns Claude Code began on its own that the held
// frames start, each ending with a result.
func (p *process) listen() (frames <-chan frame, commands []*apppb.Command, owed int, stop func()) {
	p.mu.Lock()
	held := p.idle
	p.idle, p.awake = nil, false
	l := &listener{frames: make(chan frame, frameQueue+len(held)), stop: make(chan struct{})}
	for _, f := range held {
		l.frames <- f
	}
	p.sink = l
	commands = p.commands
	p.mu.Unlock()
	return l.frames, commands, owedTurns(held), func() {
		p.mu.Lock()
		p.sink = nil
		p.mu.Unlock()
		close(l.stop)
		l.sending.Wait()
		var left []frame
		for len(l.frames) > 0 {
			left = append(left, <-l.frames)
		}
		p.mu.Lock()
		later := p.idle
		p.idle, p.awake = nil, false
		var woke func()
		for _, f := range append(left, later...) {
			if w := p.holdLocked(f); w != nil {
				woke = w
			}
		}
		refused := p.refuseWaitingLocked()
		p.mu.Unlock()
		p.queueMCPResponses(refused)
		if woke != nil {
			woke()
		}
	}
}

// maxIdle bounds the frames held while no turn listens; streamed ones go
// first, as the finished message carries what they did, and what a turn
// did goes before how it begins, asks or ends, which the turn following
// it cannot do without: its transcript keeps the rest.
const maxIdle = 4 * frameQueue

// holdLocked holds f while no turn listens, if it is of a turn Claude Code
// began on its own, and returns what to tell if that turn begins with it.
// Frames before the turn's first, and those of subagents, which stay in
// their own transcripts, are not held.
func (p *process) holdLocked(f frame) func() {
	work := beginsWork(f)
	switch {
	case f.Parent != nil && *f.Parent != "":
		return nil
	case !p.awake && !work:
		return nil
	case len(p.idle) >= frameQueue && f.Type == "stream_event":
		return nil
	case len(p.idle) >= maxIdle:
		i := evictable(p.idle)
		if i < 0 || !vital(f) && p.idle[len(p.idle)-1].Type != "result" {
			return nil
		}
		p.idle = slices.Delete(p.idle, i, i+1)
	}
	p.idle = append(p.idle, f)
	if p.awake {
		return nil
	}
	p.awake = true
	return p.woke
}

// vital says whether a held frame is one the turn following it cannot do
// without: its end, or a request Claude Code waits on.
func vital(f frame) bool { return f.Type == "result" || f.Type == "control_request" }

// evictable is the oldest of held that may go to make room: none vital,
// nor the first of a turn; -1 if there is none.
func evictable(held []frame) int {
	for i, f := range held {
		if i > 0 && held[i-1].Type != "result" && !vital(f) {
			return i
		}
	}
	return -1
}

// beginsWork says whether f shows Claude Code working on a turn.
func beginsWork(f frame) bool {
	switch f.Type {
	case "assistant", "user", "stream_event", "control_request":
		return true
	case "system":
		return f.Subtype == "init"
	}
	return false
}

// owedTurns counts the turns frames show begun, ended or not.
func owedTurns(frames []frame) int {
	n, open := 0, false
	for _, f := range frames {
		switch {
		case f.Type == "result":
			n, open = n+1, false
		case beginsWork(f):
			open = true
		}
	}
	if open {
		n++
	}
	return n
}

// isAwake says whether Claude Code began a turn on its own that no turn
// has taken up.
func (p *process) isAwake() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.awake
}

// onWoken has woke told as Claude Code begins a turn on its own.
func (p *process) onWoken(woke func()) {
	p.mu.Lock()
	p.woke = woke
	p.mu.Unlock()
}

// working records with the holder that a turn of p begins.
func (p *process) working() {
	p.mu.Lock()
	changed := p.resting
	p.resting = false
	p.mu.Unlock()
	if changed {
		p.keep()
	}
}

// rest records with the holder that p is between turns, the one that
// ended with err: what its logs held is done with, so the next Node to
// take p on starts from here. A Node letting go of the turn leaves it.
func (p *process) rest(err error) {
	// One whose follower gave up on its turn is still in it.
	if errors.Is(err, app.ErrDetached) || !p.alive() || p.isOutstanding() || p.h.Mark() != nil {
		return
	}
	p.mu.Lock()
	p.woken, p.resting = false, true
	p.mu.Unlock()
	p.keep()
}

func (p *process) isResting() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.resting
}

// markWoken records with the holder whether the turn its logs start with
// is one Claude Code began on its own.
func (p *process) markWoken(woken bool) {
	p.mu.Lock()
	changed := p.woken != woken
	p.woken = woken
	p.mu.Unlock()
	if changed {
		p.keep()
	}
}

func (p *process) send(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if err := p.h.Write(append(b, '\n')); err != nil {
		// A frame may be half written; nothing after it would parse.
		go p.kill()
		return fmt.Errorf("claude: write: %w", err)
	}
	return nil
}

// controlTimeout bounds waiting for a reply to a control request; a
// variable for tests.
var controlTimeout = 10 * time.Second

// control sends a control request and waits for Claude's reply.
func (p *process) control(ctx context.Context, request map[string]any) (controlReply, error) {
	return p.controlWithin(ctx, controlTimeout, request)
}

// controlWithin is control, waiting for the reply up to timeout.
func (p *process) controlWithin(ctx context.Context, timeout time.Duration, request map[string]any) (controlReply, error) {
	return p.checkedControl(ctx, timeout, request, nil)
}

func (p *process) checkedControl(ctx context.Context, timeout time.Duration, request map[string]any, check func() error) (controlReply, error) {
	id := newID()
	ch := make(chan controlReply, 1)
	p.mu.Lock()
	if len(p.replies) >= maxControl {
		p.mu.Unlock()
		return controlReply{}, errors.New("claude: too many control requests")
	}
	p.replies[id] = ch
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		delete(p.replies, id)
		p.mu.Unlock()
	}()
	// A stop request identifies only the task on the wire. Keep its
	// snapshot stable through the write, never while awaiting the reply.
	send := func() error {
		if check != nil {
			p.mu.Lock()
			defer p.mu.Unlock()
			if err := check(); err != nil {
				return err
			}
		}
		return p.send(map[string]any{"type": "control_request", "request_id": id, "request": request})
	}
	if err := send(); err != nil {
		return controlReply{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	select {
	case r := <-ch:
		if r.Subtype != "success" {
			return r, fmt.Errorf("claude: control request refused: %s", r.Error)
		}
		return r, nil
	case <-p.done:
		return controlReply{}, p.err
	case <-ctx.Done():
		return controlReply{}, ctx.Err()
	}
}

// respond answers a request of Claude Code's, which its holder no longer
// needs to keep.
func (p *process) respond(requestID string, response any) error {
	err := p.send(map[string]any{
		"type":     "control_response",
		"response": map[string]any{"subtype": "success", "request_id": requestID, "response": response},
	})
	if err == nil {
		_ = p.h.Unpin(requestID)
	}
	return err
}

func (p *process) alive() bool {
	select {
	case <-p.done:
		return false
	default:
		return true
	}
}

// failed ends Claude Code after a turn on it failed, unless an earlier Node
// started it: its work, which the failure says nothing of, goes on, and
// the retire loop ends it once that is known done.
func (p *process) failed() {
	if !p.inherited {
		p.kill()
		return
	}
	// Only ever set here: ended clears it, once it has rested.
	p.mu.Lock()
	if p.inTurn {
		p.outstanding = true
	}
	p.mu.Unlock()
}

// restingGiven, if set, is called as a turn given up on rests; endedLooked
// once ended has taken a turn as ended; for tests.
var restingGiven, endedLooked func()

// ended takes the turn whose result was just routed as ended. One its
// follower gave up on rests first, as the follower would have, and only
// then may a turn take the process: none starts before that result has
// gone where it belongs, nor before the logs start again here, which would
// take its own start away. The read loop reads nothing further meanwhile,
// so that no turn begun after it can be followed before then.
func (p *process) ended() {
	// Out of its turn and whether it was given up on, in one step: a
	// follower failing after sees it ended, and rests it as after any.
	p.mu.Lock()
	given := p.outstanding
	p.inTurn = false
	p.mu.Unlock()
	if endedLooked != nil {
		endedLooked()
	}
	if given {
		if restingGiven != nil {
			restingGiven()
		}
		if p.h.Mark() == nil {
			p.mu.Lock()
			p.woken, p.resting = false, true
			p.mu.Unlock()
			p.keep()
		}
	}
	p.mu.Lock()
	p.outstanding = false
	p.mu.Unlock()
}

// isOutstanding says a turn on it was given up by its follower and has not
// ended since.
func (p *process) isOutstanding() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.outstanding
}

// takeRecovered is what was kept of a turn an earlier Node left running,
// once: nil if there was none.
func (p *process) takeRecovered() *sent {
	p.mu.Lock()
	defer p.mu.Unlock()
	r := p.recovered
	p.recovered = nil
	return r
}

// kill ends Claude Code and everything it started, allowing a bounded grace
// period on platforms that support graceful termination.
func (p *process) kill() { p.logged(p.end()) }

// abort ends Claude Code at once, without a word to it: told its input
// ended, or asked to end, one waiting on a tool call takes the call for
// interrupted and asks the model on, before it ends.
func (p *process) abort() { p.logged(p.endNow()) }

// close lets an idle Claude Code finish writing its transcript, then kills
// it if it lingers; what it leaves running goes with it.
func (p *process) close() { p.logged(p.endIdle()) }

func (p *process) logged(err error) {
	if err != nil {
		slog.Warn("a Claude Code may still run", "pid", p.h.Pid, "error", err)
	}
}

// endIdle, end and endNow are close, kill and abort, each within a bound
// whatever Claude Code or its holder does: an error says what may still
// run. The holder is told on the side, as one that is wedged takes nothing.
func (p *process) endIdle() error {
	go p.h.CloseInput()
	if p.endsWithin(closeGrace) {
		p.h.Forget()
		return nil
	}
	return p.end()
}

func (p *process) end() error {
	go func() {
		p.h.CloseInput()
		p.h.Terminate()
	}()
	p.endsWithin(termGrace)
	return p.endNow()
}

func (p *process) endNow() error {
	// What it left running goes too, if it ended by itself.
	go p.h.Kill()
	if !p.endsWithin(forceAfter) {
		if err := p.h.Force(); err != nil {
			p.h.Release()
			return fmt.Errorf("claude: %w", err)
		}
		// Its output has ended with the connection.
		p.endsWithin(exitGrace)
	}
	p.h.Forget()
	return nil
}

func (p *process) endsWithin(d time.Duration) bool {
	select {
	case <-p.done:
		return true
	case <-time.After(d):
		return false
	}
}

// detach lets go of Claude Code, leaving it running for the next Node.
func (p *process) detach() {
	p.h.Release()
	<-p.done
}

func newID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return uuidString(hex.EncodeToString(b))
}

// uuidString formats 32 hex digits as a UUID.
func uuidString(h string) string {
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}
