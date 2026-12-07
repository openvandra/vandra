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
	if r.rec != nil {
		r.store.unkeep(r.rec)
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
	if r.rec != nil {
		r.store.keep(r.rec, &r.conv)
	}
	if r.seeded != "" {
		// Read by Claude Code as it started: the run has its own now.
		_ = os.Remove(r.seeded)
		r.seeded = ""
	}
	return nil
}

// Release ends the runs answering session, and removes their sessions.
func (a *Agent) Release(_ context.Context, session string) error {
	a.bridgeRuns().CloseSession(session)
	if s := a.engineStore(); s != nil {
		s.dropSession(session)
		a.mu.Lock()
		_ = os.Remove(a.Engine) // Only an empty engine root.
		a.mu.Unlock()
	}
	return nil
}

func (a *Agent) bridgeRuns() *bridgeconv.Runs[*run] {
	a.runsOnce.Do(func() { a.runs = &bridgeconv.Runs[*run]{Max: maxRuns} })
	return a.runs
}

// engineStore keeps the engine's sessions, under Engine; nil without one.
func (a *Agent) engineStore() *engineStore {
	if a.Engine == "" {
		return nil
	}
	a.storeOnce.Do(func() { a.store = &engineStore{root: a.Engine, projects: a.Projects} })
	return a.store
}

func bridgeError(kind apppb.BridgeErrorKind, msg string) *apppb.BridgeEvent {
	return &apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Error{Error: &apppb.BridgeError{Kind: kind, Message: msg}}}
}

// startRun starts a Claude Code for the caller's conversation: resuming
// the engine session that answered it, where resume says and one is kept,
// else with the conversation so far. A session kept that Claude Code
// cannot resume is told as staleSession, and goes.
func (a *Agent) startRun(ctx context.Context, caller app.BridgeCaller, p *app.Provider, turn *apppb.BridgeTurn, model, group, settings string, resume bool) (*run, bridgeconv.Input, error) {
	r := &run{claude: newID(), model: model, windows: &a.windows, settings: settings}
	var input bridgeconv.Input
	resumed := false
	s := a.engineStore()
	if s != nil {
		var rec *stored
		if resume {
			rec, r.conv, input, resumed = s.take(group, settings, turn)
		}
		if resumed {
			r.claude = rec.claude
		} else {
			rec, _ = s.create(group, caller.Session, settings, r.claude)
		}
		r.rec, r.store = rec, s
	}
	a.mu.Lock()
	var dir string
	var err error
	if a.Engine != "" {
		err = os.MkdirAll(a.Engine, 0o700)
	}
	switch {
	case err != nil:
	case r.rec != nil:
		// Its own, for as long as it is kept: Claude Code tells the model
		// where it runs, and of a move when resumed elsewhere.
		dir = s.work(r.rec)
		err = os.MkdirAll(dir, 0o700)
	default:
		dir, err = os.MkdirTemp(a.Engine, "vandra-bridge-")
	}
	a.mu.Unlock()
	r.dir = dir
	if err != nil {
		r.close()
		return nil, bridgeconv.Input{}, err
	}
	work, err := filepath.EvalSymlinks(dir)
	if err != nil {
		r.close()
		return nil, bridgeconv.Input{}, err
	}
	r.project = filepath.Join(a.Projects, projectFolder(work))
	// Its project folder, among the user's, links to its session's folder
	// in the store while it runs; where none can be made, it keeps nothing.
	if r.rec != nil && (os.MkdirAll(a.Projects, 0o700) != nil || os.Symlink(s.folder(r.rec), r.project) != nil) {
		s.release(r.rec, resumed)
		r.rec, r.claude, r.conv, input, resumed = nil, newID(), bridgeconv.Conversation{}, bridgeconv.Input{}, false
	}
	r.linked = r.rec != nil
	a.mu.Lock()
	if a.engineFolders == nil {
		a.engineFolders = map[string]string{}
	}
	a.engineFolders[projectFolder(work)] = r.claude
	a.mu.Unlock()
	r.cleanup = func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		delete(a.engineFolders, projectFolder(work))
		if a.Engine != "" {
			// Only empty folders, never another run's files.
			_ = os.Remove(filepath.Join(a.Engine, "work"))
			_ = os.Remove(a.Engine)
		}
	}
	fail := func(err error) (*run, bridgeconv.Input, error) {
		r.close()
		return nil, bridgeconv.Input{}, err
	}
	from := ""
	if !resumed {
		var tokens int64
		if seed, ok := a.seedFrom(ctx, caller, &r.conv, turn, dir); ok {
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
	proc, err := start(ctx, nil, socket, a.Command, engineArgs(p, turn, model, system, appended, r.claude, from, resumed, r.rec != nil), env, work, tools, true)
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

// closeAllRuns ends every run, as the Agent closes, and removes the
// sessions they answered in: none outlives this process.
func (a *Agent) closeAllRuns() {
	a.bridgeRuns().CloseAll()
	if s := a.engineStore(); s != nil {
		s.close()
	}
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
