package claude

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/internal/bridgeconv"
	"github.com/Bowl42/vandra/internal/apppb"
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

// maxRuns bounds the Claude Codes kept answering bridged conversations,
// each a process of 150 to 350 MB: 24, as many conversations as a
// requester's agent and its subagents keep going at once, stay within a
// small machine's memory beside its own work. Past them the least
// recently used makes room: one between turns is resumed, the model's
// cache still warm; one waiting on calls cannot be, and is ended last.
const maxRuns = 24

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
	"CLAUDE_CODE_DISABLE_AUTO_MEMORY=1",
	"DISABLE_AUTO_COMPACT=1",
	"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1",
	"ENABLE_CLAUDEAI_MCP_SERVERS=0",
	"ENABLE_TOOL_SEARCH=false",
	// The requester's tools under their own names, not mcp__vandra__'s.
	"CLAUDE_AGENT_SDK_MCP_NO_PREFIX=1",
	"CLAUDE_CODE_DISABLE_EXPLORE_PLAN_AGENTS=1", "CLAUDE_CODE_DISABLE_BUNDLED_SKILLS=1",
	"CLAUDE_CODE_DISABLE_CLAUDE_API_SKILL=1", "CLAUDE_CODE_DISABLE_CLAUDE_CODE_SKILL=1",
	// The requester's tool descriptions whole, as long as they are.
	"CLAUDE_CODE_MAX_MCP_DESCRIPTION_LENGTH=1048576",
	// Its tools' results whole too: the requester bounds its own. Longer
	// ones Claude Code would save to a file of its own, and tell the model
	// where on this machine, or that it could not.
	"MAX_MCP_OUTPUT_TOKENS=100000000",
}

// Serve answers turn through this user's Claude Code sign-in: a Claude
// Code with its own tools off, the requester's offered through Vandra's
// MCP server, each call parked until the conversation's next request
// carries its result.
func (a *Agent) Serve(ctx context.Context, caller app.BridgeCaller, p *app.Provider, turn *apppb.BridgeTurn, send func(*apppb.BridgeEvent) error) error {
	if len(turn.GetItems()) == 0 {
		return send(bridgeError(apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_INVALID, "no messages"))
	}
	model, unlisted := engineModel(p, turn.GetModel())
	if unlisted != nil {
		return send(bridgeError(unlisted.Kind, unlisted.Error()))
	}
	group := bridgeconv.Group(caller.Node, caller.Session, providerKey(p), turn)
	settings := bridgeconv.Settings(turn)
	r, input, err := a.bridgeRuns().Claim(ctx, group, caller.Session, turn,
		func(r *run) bool { return r.settings == settings },
		func(ctx context.Context) (*run, bridgeconv.Input, error) {
			r, in, err := a.startRun(ctx, caller, p, turn, model, group, settings, true)
			var stale *staleSession
			if errors.As(err, &stale) && ctx.Err() == nil {
				return a.startRun(ctx, caller, p, turn, model, group, settings, false)
			}
			return r, in, err
		})
	if err != nil {
		var refused *bridgeconv.Refusal
		if errors.As(err, &refused) {
			return send(refused.Event())
		}
		return err
	}
	ok := false
	defer func() { a.bridgeRuns().Release(r, ok) }()
	if r.work != r.dir {
		// Each request's own way to the caller's records.
		r.records = caller.Records
	}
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
	if r.records == nil || stop == apppb.BridgeStopReason_BRIDGE_STOP_REASON_TOOL {
		return nil
	}
	// The caller, told the stop, still takes the record of the answer;
	// one waiting on calls cannot be resumed, so is not kept. Kept
	// whether or not the caller's agent is still there, as the next
	// request goes on from it.
	keepCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordKeep)
	defer cancel()
	r.keep(keepCtx)
	return nil
}

// Release ends the runs answering session, all or those a stopped turn
// left, as ended says.
func (a *Agent) Release(_ context.Context, session string, ended bool) error {
	a.bridgeRuns().CloseSession(session, ended)
	a.mu.Lock()
	if a.Engine != "" {
		_ = os.Remove(a.Engine) // Only an empty engine root.
	}
	a.mu.Unlock()
	return nil
}

func (a *Agent) bridgeRuns() *bridgeconv.Runs[*run] {
	a.runsOnce.Do(func() { a.runs = &bridgeconv.Runs[*run]{Max: maxRuns} })
	return a.runs
}

func bridgeError(kind apppb.BridgeErrorKind, msg string) *apppb.BridgeEvent {
	return &apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Error{Error: &apppb.BridgeError{Kind: kind, Message: msg}}}
}

// sweepEngine removes, once, what a process that ended without closing
// its runs left: their folders, and the links to them among projects.
func (a *Agent) sweepEngine() {
	if a.engineSwept || a.Engine == "" {
		return
	}
	a.engineSwept = true
	if links, err := os.ReadDir(a.Projects); err == nil {
		for _, l := range links {
			path := filepath.Join(a.Projects, l.Name())
			if target, err := os.Readlink(path); err == nil && l.Type()&fs.ModeSymlink != 0 && filepath.Dir(target) == a.Engine {
				_ = os.Remove(path)
			}
		}
	}
	if left, err := filepath.Glob(filepath.Join(a.Engine, "vandra-bridge-*")); err == nil {
		for _, dir := range left {
			_ = os.RemoveAll(dir)
		}
	}
}

// freeSession tells whether no run answers in session, whose working
// folder is under root, ending one that holds it between answers: the
// caller's record of it may have gone on elsewhere since.
func (a *Agent) freeSession(root, session string) bool {
	project := projectFolder(filepath.Join(root, session))
	a.mu.Lock()
	_, live := a.engineFolders[project]
	a.mu.Unlock()
	if !live {
		return true
	}
	if a.bridgeRuns().Drop(func(r *run) bool { return r.claude == session }) {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	_, live = a.engineFolders[project]
	return !live
}

// startRun starts a Claude Code for the caller's conversation: resuming
// the session whose record the caller keeps, where resume says and one
// goes on as turn does, else with the conversation so far. A record Claude
// Code cannot resume is told as staleSession.
func (a *Agent) startRun(ctx context.Context, caller app.BridgeCaller, p *app.Provider, turn *apppb.BridgeTurn, model, group, settings string, resume bool) (*run, bridgeconv.Input, error) {
	r := &run{claude: newID(), model: model, windows: &a.windows, settings: settings}
	fail := func(err error) (*run, bridgeconv.Input, error) {
		r.close()
		return nil, bridgeconv.Input{}, err
	}
	a.mu.Lock()
	a.sweepEngine()
	var err error
	if a.Engine != "" {
		err = os.MkdirAll(a.Engine, 0o700)
	}
	if err == nil {
		// The run's own: its system prompt, a seed, its record.
		r.dir, err = os.MkdirTemp(a.Engine, "vandra-bridge-")
	}
	a.mu.Unlock()
	if err != nil {
		return fail(err)
	}
	r.work = r.dir
	var root string
	if caller.Records != nil {
		var werr error
		if root, werr = engineWorkRoot(); werr != nil {
			slog.Warn("bridge records not kept", "agent", "claude", "error", werr)
		}
	}
	var input bridgeconv.Input
	resumed := false
	if root != "" {
		r.records = caller.Records
		if resume {
			var got recalled
			got, resumed = recall(ctx, caller.Records, settings, turn, func(id string) bool { return a.freeSession(root, id) })
			if resumed {
				// Taken only as Claude Code would have written it here.
				if err := validRecord(got.data, got.session, workForms(filepath.Join(root, got.session), got.session)); err != nil {
					slog.Warn("bridge record given back refused", "agent", "claude", "error", err)
					resumed = false
				}
			}
			if resumed {
				if err := os.WriteFile(filepath.Join(r.dir, got.session+".jsonl"), got.data, 0o600); err != nil {
					return fail(err)
				}
				r.claude, r.conv, input, r.sent = got.session, got.conv, got.in, int64(len(got.data))
			}
		}
		// Named for the session, alike wherever it goes on.
		r.work = filepath.Join(root, r.claude)
	}
	work := r.work
	project := projectFolder(work)
	a.mu.Lock()
	if a.engineFolders == nil {
		a.engineFolders = map[string]string{}
	}
	_, taken := a.engineFolders[project]
	if !taken {
		a.engineFolders[project] = r.claude
	}
	a.mu.Unlock()
	if taken {
		// Resumed meanwhile by another request of the conversation.
		r.work = ""
		return fail(&staleSession{errors.New("the session is answering in another run")})
	}
	r.cleanup = func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		delete(a.engineFolders, project)
		if a.Engine != "" {
			_ = os.Remove(a.Engine) // Only once empty.
		}
	}
	if work != r.dir {
		if _, err := engineWork(root, r.claude); err != nil {
			r.work = ""
			return fail(err)
		}
	}
	r.project = filepath.Join(a.Projects, project)
	if r.records != nil {
		// Its project folder, among the user's, links to the run's own
		// while it runs.
		_ = os.Remove(r.project) // A link a run that did not end left.
		if err := os.MkdirAll(a.Projects, 0o700); err != nil {
			return fail(err)
		}
		if err := os.Symlink(r.dir, r.project); err != nil {
			return fail(err)
		}
		r.linked = true
	}
	from := ""
	if !resumed {
		var tokens int64
		if seed, ok := a.seedFrom(ctx, caller, &r.conv, turn, r.dir); ok {
			from, input, r.seeded, tokens = seed.path, seed.in, seed.path, seed.tokens
		} else {
			input = r.conv.Start(turn)
			tokens = bridgeconv.Estimate(input)
		}
		if err := bridgeconv.Fits(tokens, a.windows.Of(r.model)); err != nil {
			return fail(err)
		}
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
	// No bound of the requester's on the answer: its Claude Code assumes
	// one for a model it knows only by name, as "opus", where this Claude
	// Code knows the model's own, as a session of its own would use.
	env = append(settingsEnv(env), engineVars...)
	// Within this process: a run ends with the Node, its requester's
	// conversation resuming it in another.
	proc, err := start(ctx, nil, socket, a.Command, engineArgs(p, turn, model, system, appended, r.claude, from, resumed, r.records != nil), env, work, tools, true)
	if err != nil && resumed {
		return fail(&staleSession{err})
	}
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

// engineArgs starts session, resuming it, forking the caller's seed record
// into it, or anew; kept says Claude Code is to record it.
func engineArgs(p *app.Provider, turn *apppb.BridgeTurn, model, system string, appended bool, session, from string, resumed, kept bool) []string {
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
		"--safe-mode", "--setting-sources", "", "--disable-slash-commands",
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
	if !kept {
		args = append(args, "--no-session-persistence")
	}
	switch {
	case resumed:
		args = append(args, "--resume", session)
	case from != "":
		args = append(args, "--resume", from, "--fork-session", "--session-id", session, "--system-prompt-snapshot", "off")
	default:
		args = append(args, "--session-id", session)
	}
	if model != "" {
		args = append(args, "--model", model)
	}
	if e := turn.GetEffort(); e != "" {
		args = append(args, "--effort", e)
	}
	return args
}

// engineModel is the model to answer with: the one asked, exactly, if p
// lists it, or for Claude Code's own sign-in, an account or a provider
// listing none, if Claude Code can take it as an argument; refused
// otherwise. Its own names, as "opus", mean here what they mean to this
// Claude Code. Only none asked takes a default: p's first, else Claude
// Code's own.
func engineModel(p *app.Provider, asked string) (string, *bridgeconv.Refusal) {
	switch {
	case p != nil && len(p.Models) != 0 && asked == "":
		return p.Models[0], nil
	case p != nil && len(p.Models) != 0:
		if slices.Contains(p.Models, asked) {
			return asked, nil
		}
		return "", bridgeconv.Unlisted("provider "+p.Name, asked)
	case asked == "" || validModelArg(asked):
		return asked, nil
	case p != nil:
		return "", bridgeconv.Unlisted("provider "+p.Name, asked)
	}
	return "", bridgeconv.Unlisted("Claude Code's own sign-in", asked)
}

// validModelArg keeps a model the requester named to one Claude Code
// could take as an argument.
func validModelArg(m string) bool {
	return m != "" && len(m) <= 128 && m[0] != '-' && !strings.ContainsFunc(m, func(c rune) bool {
		return !strings.ContainsRune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-._[]/:@", c)
	})
}

// staleSession is a kept session Claude Code could not resume.
type staleSession struct{ err error }

func (e *staleSession) Error() string { return e.err.Error() }
func (e *staleSession) Unwrap() error { return e.err }

// closeAllRuns ends every run, as the Agent closes: none outlives this
// process.
func (a *Agent) closeAllRuns() {
	a.bridgeRuns().CloseAll()
}

// String names a run in errors.
func (r *run) String() string { return fmt.Sprintf("bridge run in %s", r.dir) }

// engineProjects snapshots the folders excluded from history and usage indexing.
func (a *Agent) engineProjects() map[string]bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	folders := make(map[string]bool, len(a.engineFolders))
	for folder := range a.engineFolders {
		folders[folder] = true
	}
	return folders
}
