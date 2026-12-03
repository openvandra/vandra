package claude

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"github.com/Bowl42/vandra/internal/app/internal/bridgeconv"
)

// reservedTools are names Claude Code keeps for tools of its own and
// drops from those it is given, as it does ToolSearch with its own search
// off: the requester's go by Vandra's server's name for them instead.
var reservedTools = map[string]bool{"ToolSearch": true}

// engineToolName is the name the engine's Claude Code offers the
// requester's tool name under: its own, but for those Claude Code keeps.
func engineToolName(name string) string {
	if reservedTools[name] {
		return "mcp__vandra__" + name
	}
	return name
}

const (
	// maxRuns bounds the Claude Codes kept answering bridged conversations;
	// idle ones make room.
	maxRuns = 8
	// runIdle is how long a run waits for its conversation's next request,
	// parked tool calls included, before it is ended.
	runIdle = 15 * time.Minute
)

// engineVars keep a Claude Code answering for another agent from acting
// on its own: no compaction of its own (the requester compacts), no calls
// home beyond the model's, no cloud MCP servers, no deferred tools, and
// nothing of this machine's in the conversation: no CLAUDE.md, of the
// user or of a project, no auto memory, read or written, and, with safe
// mode, none of the user's skills, agents, plugins or output styles; nor
// the skills and agents Claude Code brings, which it lists as the
// requester's tools are named Skill and Agent. The user's sign-in stays,
// as --bare would not keep it.
var engineVars = []string{
	"CLAUDE_CODE_DISABLE_CLAUDE_MDS=1",
	"CLAUDE_CODE_DISABLE_AUTO_MEMORY=1",
	"DISABLE_AUTO_COMPACT=1",
	"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1",
	"ENABLE_CLAUDEAI_MCP_SERVERS=0",
	"ENABLE_TOOL_SEARCH=false",
	// The requester's tools under their own names, not mcp__vandra__'s.
	"CLAUDE_AGENT_SDK_MCP_NO_PREFIX=1",
	"CLAUDE_CODE_SAFE_MODE=1",
	"CLAUDE_CODE_DISABLE_EXPLORE_PLAN_AGENTS=1", "CLAUDE_CODE_DISABLE_BUNDLED_SKILLS=1",
	"CLAUDE_CODE_DISABLE_CLAUDE_API_SKILL=1", "CLAUDE_CODE_DISABLE_CLAUDE_CODE_SKILL=1",
	// The requester's tool descriptions whole, as long as they are.
	"CLAUDE_CODE_MAX_MCP_DESCRIPTION_LENGTH=1048576",
}

// Serve answers turn through this user's Claude Code sign-in: a Claude
// Code with its own tools off, the requester's offered through Vandra's
// MCP server, each call parked until the conversation's next request
// carries its result.
func (a *Agent) Serve(ctx context.Context, caller app.BridgeCaller, p *app.Provider, turn *apppb.BridgeTurn, send func(*apppb.BridgeEvent) error) error {
	if len(turn.GetItems()) == 0 {
		return send(bridgeError(apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_INVALID, "no messages"))
	}
	who := caller.Session
	if who == "" {
		who = caller.Node
	}
	key := bridgeconv.RunKey(who, providerKey(p), turn)
	settings := bridgeconv.Settings(turn)
	r, input, err := a.bridgeRuns().Claim(ctx, key, caller.Session, turn,
		func(r *run) bool { return r.settings == settings },
		func(ctx context.Context) (*run, bridgeconv.Input, error) {
			r, input, err := a.startRun(ctx, key, caller, p, turn)
			if err == nil {
				r.settings = settings
			}
			return r, input, err
		})
	if err != nil {
		var refused *bridgeconv.Refusal
		if errors.As(err, &refused) {
			return send(bridgeError(refused.Kind, refused.Error()))
		}
		return err
	}
	ok := false
	defer func() { a.bridgeRuns().Release(key, r, ok) }()
	if err := r.give(input); err != nil {
		return err
	}
	emitted, stop, err := r.answer(ctx, caller, send)
	if err != nil || stop == apppb.BridgeStopReason_BRIDGE_STOP_REASON_UNSPECIFIED {
		return err
	}
	r.conv.Served(turn, emitted, stop)
	ok = true
	if r.seeded != "" {
		// Read by Claude Code as it started: the run has its own now.
		_ = os.Remove(r.seeded)
		r.seeded = ""
	}
	return a.store().save(a.Projects, key, record{Claude: r.claude, Conv: r.conv.State()})
}

// Release ends the runs answering session.
func (a *Agent) Release(_ context.Context, session string) error {
	a.bridgeRuns().CloseSession(session)
	return nil
}

func (a *Agent) bridgeRuns() *bridgeconv.Runs[*run] {
	a.runsOnce.Do(func() { a.runs = &bridgeconv.Runs[*run]{Max: maxRuns, Idle: runIdle} })
	return a.runs
}

func bridgeError(kind apppb.BridgeErrorKind, msg string) *apppb.BridgeEvent {
	return &apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Error{Error: &apppb.BridgeError{Kind: kind, Message: msg}}}
}

// startRun starts a Claude Code for turn's conversation, with provider p
// or its own sign-in. Where the engine kept the conversation, as far as
// turn goes on from, the Claude Code session that answered it resumes;
// where the caller is a Claude Code, a new session goes on from its own
// record; else a new one is told the conversation so far.
func (a *Agent) startRun(ctx context.Context, key string, caller app.BridgeCaller, p *app.Provider, turn *apppb.BridgeTurn) (*run, bridgeconv.Input, error) {
	work, err := a.store().open(a.Projects)
	if err != nil {
		return nil, bridgeconv.Input{}, err
	}
	r := &run{claude: newID(), model: engineModel(p, turn.GetModel()), windows: &a.windows}
	var input bridgeconv.Input
	resumed := false
	if rec, ok := a.store().load(a.Projects, key); ok && len(rec.Conv.Pending) == 0 {
		conv := bridgeconv.Restored(rec.Conv)
		if in, ok := conv.Follows(turn); ok {
			r.claude, r.conv, input, resumed = rec.Claude, conv, in, true
		}
	}
	from := ""
	var tokens int64
	if resumed {
		from = r.claude
	} else if seed, ok := a.seedFrom(ctx, caller, &r.conv, turn); ok {
		from, input, r.seeded, tokens = seed.path, seed.in, seed.path, seed.tokens
	}
	if from == "" {
		input = r.conv.Start(turn)
		tokens = bridgeconv.Estimate(input)
	}
	if err := bridgeconv.Fits(tokens, a.windows.Of(r.model)); err != nil && !resumed {
		if r.seeded != "" {
			_ = os.Remove(r.seeded)
		}
		return nil, bridgeconv.Input{}, err
	}
	if !resumed {
		// Kept before Claude Code writes, so that what it writes is found.
		if err := a.store().save(a.Projects, key, record{Claude: r.claude, Conv: r.conv.State()}); err != nil {
			return nil, bridgeconv.Input{}, err
		}
	}
	fail := func(err error) (*run, bridgeconv.Input, error) {
		if r.dir != "" {
			_ = os.RemoveAll(r.dir)
		}
		if r.seeded != "" {
			_ = os.Remove(r.seeded)
		}
		return nil, bridgeconv.Input{}, err
	}
	if r.dir, err = os.MkdirTemp("", "vandra-bridge-"); err != nil {
		return fail(err)
	}
	body, appended := engineSystem(turn.GetSystem())
	system := filepath.Join(r.dir, ".system")
	if err := os.WriteFile(system, []byte(body), 0o600); err != nil {
		return fail(err)
	}
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	socket, err := a.socket("bridge/" + hex.EncodeToString(b))
	if err != nil {
		return fail(err)
	}
	tools := make([]app.Tool, 0, len(turn.GetTools()))
	r.tools = make(map[string]string, len(turn.GetTools()))
	for _, t := range turn.GetTools() {
		name := engineToolName(t.GetName())
		tools = append(tools, app.Tool{Name: name, Description: t.GetDescription(), Schema: []byte(t.GetSchema())})
		r.tools[name] = t.GetName()
	}
	env, err := providerEnv(os.Environ(), p)
	if err != nil {
		return fail(err)
	}
	env = append(env, engineVars...)
	if n := turn.GetMaxTokens(); n > 0 {
		// The bound on the answer the requester asked.
		env = append(env, "CLAUDE_CODE_MAX_OUTPUT_TOKENS="+strconv.Itoa(int(n)))
	}
	// Within this process: a run ends with the Node, its requester's
	// conversation resuming it in another.
	proc, err := start(ctx, nil, socket, a.Command, engineArgs(p, turn, system, appended, r.claude, from), env, work, tools, true)
	if err != nil {
		return fail(err)
	}
	r.p = proc
	r.frames, _, _, r.stopListening = proc.listen()
	runCtx, cancel := context.WithCancel(context.Background())
	r.cancel = cancel
	r.stopServing = proc.serve(runCtx, &engineOutput{r: r}, nil)
	return r, input, nil
}

// engineArgs run Claude Code as session, going on from from: the same
// session to resume it, a record's path to fork it, none to start anew.
func engineArgs(p *app.Provider, turn *apppb.BridgeTurn, system string, appended bool, session, from string) []string {
	// The user's hooks are for their own sessions, not this one.
	settings := providerSettings(p)
	settings["disableAllHooks"] = true
	settings["autoMemoryEnabled"] = false
	// No attribution of Claude Code's own: the requester's prompt says.
	settings["attribution"] = map[string]string{"commit": "", "pr": ""}
	b, _ := json.Marshal(settings)
	// Only the requester's tools, allowed by name: bypassing permissions
	// is refused to root, as a server's Node often is.
	allowed := []string{"mcp__vandra"}
	for _, t := range turn.GetTools() {
		allowed = append(allowed, engineToolName(t.GetName()))
	}
	args := []string{
		"--print", "--verbose",
		"--input-format", "stream-json", "--output-format", "stream-json",
		"--include-partial-messages",
		// No tool of its own: every call is the requester's, through MCP.
		"--tools", "", "--strict-mcp-config",
		"--permission-mode", "default", "--allowedTools", strings.Join(allowed, ","),
		"--settings", string(b),
	}
	// The requester's system prompt in place of Claude Code's, whose
	// sections speak of this machine and Claude Code's own tools; appended
	// to an empty one where the requester's was appended, as Claude Code
	// then opens with the same line.
	if appended {
		args = append(args, "--system-prompt", "", "--append-system-prompt-file", system)
	} else {
		args = append(args, "--system-prompt-file", system)
	}
	switch from {
	case "":
		args = append(args, "--session-id", session)
	case session:
		// The prompt as asked now, not as it was recorded.
		args = append(args, "--resume", session, "--system-prompt-snapshot", "off")
	default:
		args = append(args, "--resume", from, "--fork-session", "--session-id", session, "--system-prompt-snapshot", "off")
	}
	if m := engineModel(p, turn.GetModel()); m != "" {
		args = append(args, "--model", m)
	}
	if e := turn.GetEffort(); e != "" {
		args = append(args, "--effort", e)
	}
	return args
}

func (a *Agent) store() *engineStore {
	a.storeOnce.Do(func() {
		dir := a.Engine
		if dir == "" {
			dir, _ = os.MkdirTemp("", "vandra-engine-")
		}
		a.engine = &engineStore{dir: dir}
	})
	return a.engine
}

// engineModel is the model to answer with: one p offers, the one asked if
// it is among them; else the one asked if Claude Code could take it as its
// own; else Claude Code's choice.
func engineModel(p *app.Provider, asked string) string {
	if p != nil && len(p.Models) != 0 {
		if slices.Contains(p.Models, asked) {
			return asked
		}
		return p.Models[0]
	}
	if validModelArg(asked) {
		return asked
	}
	return ""
}

// validModelArg keeps a model the requester named to one Claude Code could
// take as its own.
func validModelArg(m string) bool {
	return strings.HasPrefix(m, "claude-") && len(m) <= 128 && !strings.ContainsFunc(m, func(c rune) bool {
		return !strings.ContainsRune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-._[]", c)
	})
}

// closeAllRuns ends every run, as the Agent closes.
func (a *Agent) closeAllRuns() { a.bridgeRuns().CloseAll() }

// String names a run in errors.
func (r *run) String() string { return fmt.Sprintf("bridge run in %s", r.dir) }
