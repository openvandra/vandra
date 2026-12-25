package claude

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/internal/bridgeconv"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/bridge"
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
func (a *Agent) Serve(ctx context.Context, caller app.BridgeCaller, p *app.Provider, turn *apppb.BridgeTurn, send func(*apppb.BridgeEvent) error) (result error) {
	defer clear(turn.SealKey)
	if a.EngineOnly {
		send = bridge.ExitEvents(send)
		defer bridge.ExitResult(ctx, &result)
	}
	if caller.GrantID != "" {
		caller.Node += "/" + caller.GrantID
	}
	if len(turn.GetItems()) == 0 {
		return send(bridgeError(apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_INVALID, "no messages"))
	}
	model, unlisted := engineModel(p, turn.GetModel())
	if unlisted != nil {
		return send(bridgeError(unlisted.Kind, unlisted.Error()))
	}
	identity := a.nativeIdentity()
	if a.Engine != "" {
		if err := a.nativeAccountChanged(identity); err != nil {
			return err
		}
	}
	group := bridgeconv.Group(caller.Node, caller.Session, providerKey(p)+"\x00"+identity, turn)
	key := runKey(caller, turn)
	settings, base := bridgeconv.Settings(turn), baseSettings(turn)
	r, input, err := a.bridgeRuns().Claim(ctx, group, caller.Session, turn,
		func(r *run) bool {
			return (r.settings == settings || r.grown(turn, base))
		},
		func(ctx context.Context) (*run, bridgeconv.Input, error) {
			return a.startKeptRun(ctx, caller, p, turn, model, key, settings, group, identity)
		})
	if errors.Is(err, errNativeNeeded) {
		return send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_NativeNeeded{NativeNeeded: &apppb.BridgeNativeNeeded{}}})
	}
	if err != nil {
		var refused *bridgeconv.Refusal
		if errors.As(err, &refused) {
			slog.Info("bridge turn refused", append([]any{"group", group[:8]}, bridge.FailureCause(refused.Event().GetError()).Attrs()...)...)
			return send(refused.Event())
		}
		slog.Info("bridge turn not started", append([]any{"group", group[:8]}, turnCause(ctx, bridge.Cause{}, err).Attrs()...)...)
		return err
	}
	return a.serveOn(ctx, r, caller, turn, settings, input, send)
}

// serveOn has r answer turn, given input.
func (a *Agent) serveOn(ctx context.Context, r *run, caller app.BridgeCaller, turn *apppb.BridgeTurn, settings string, input bridgeconv.Input, send func(*apppb.BridgeEvent) error) (err error) {
	ok, retry := false, false
	var stop apppb.BridgeStopReason
	began := time.Now()
	r.failure = bridge.Cause{}
	defer func() {
		outcome := strings.ToLower(strings.TrimPrefix(stop.String(), "BRIDGE_STOP_REASON_"))
		switch {
		case retry:
			outcome = "failed_kept"
		case !ok:
			outcome = "failed"
		}
		attrs := []any{"run", a.bridgeRuns().ID(r), "outcome", outcome, "pending", len(r.conv.Pending()), "took", time.Since(began).Round(time.Millisecond).String()}
		var why []any
		if !ok {
			why = turnCause(ctx, r.failure, err).Attrs()
			attrs = append(attrs, why...)
		}
		slog.Info("bridge turn answered", attrs...)
		if retry {
			a.bridgeRuns().Retry(r, why...)
		} else {
			a.bridgeRuns().Release(r, ok, why...)
		}
		a.trimKept()
	}()
	r.sealMu.Lock()
	r.sealKey = turn.SealKey
	r.sealMu.Unlock()
	turn.SealKey = nil
	defer r.clearSealKey()
	if r.retryKey != "" {
		r.retryAnchor = retryDigest(turn.GetItems())
		if err := a.saveRetryPoint(r.retryKey, retryPoint{Anchor: r.retryAnchor}); err != nil {
			slog.Warn("bridge earlier retry replay not forgotten", "agent", "claude")
		}
	}
	if r.settings != settings {
		if err := r.grow(ctx, turn, settings); err != nil {
			return err
		}
	}
	if err := a.beginKept(r); err != nil {
		return err
	}
	if err := r.give(input); err != nil {
		return err
	}
	var terminal *apppb.BridgeEvent
	var emitted []string
	var settled bool
	emitted, stop, settled, err = r.answer(ctx, caller, func(e *apppb.BridgeEvent) error {
		if e.GetStop() != nil {
			terminal = e
			return nil
		}
		if err := send(e); err != nil {
			if r.failure.Class == "" {
				r.failure = bridge.Cause{Class: bridge.CauseRequesterGone}
			}
			return err
		}
		return nil
	})
	if r.forkKeptID != "" && r.served == 0 {
		_ = os.Remove(r.forkSeed())
	}
	if err == nil && stop == apppb.BridgeStopReason_BRIDGE_STOP_REASON_UNSPECIFIED && settled && ctx.Err() == nil && r.Alive() {
		// The model's request failed, Claude Code's session intact: its
		// retry goes on in this run, its cache warm.
		r.conv.Failed(turn)
		retry = true
		return nil
	}
	if err != nil || stop == apppb.BridgeStopReason_BRIDGE_STOP_REASON_UNSPECIFIED {
		return err
	}
	r.conv.Served(turn, emitted, stop)
	r.served++
	if err := a.exportNative(ctx, r, turn.GetNative(), stop, send); err != nil {
		return err
	}
	if terminal != nil {
		if err := send(terminal); err != nil {
			return err
		}
	}
	ok = true
	return nil
}

// turnCause is why a request failed: as its answer said, else as its
// context or error does, an error of the engine's own being its process's
// or files'.
func turnCause(ctx context.Context, said bridge.Cause, err error) bridge.Cause {
	switch {
	case said.Class != "":
		return said
	case errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded):
		return bridge.Cause{Class: bridge.CauseDeadline}
	case ctx.Err() != nil || errors.Is(err, context.Canceled):
		return bridge.Cause{Class: bridge.CauseCancelled}
	case err != nil:
		return bridge.Cause{Class: bridge.CauseEngineIO}
	}
	return bridge.Cause{Class: bridge.CauseNoStop}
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
	a.runsOnce.Do(func() { a.runs = &bridgeconv.Runs[*run]{Max: maxRuns, Exit: a.EngineOnly} })
	return a.runs
}

func bridgeError(kind apppb.BridgeErrorKind, msg string) *apppb.BridgeEvent {
	return &apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Error{Error: &apppb.BridgeError{Kind: kind, Message: msg}}}
}

// engineArgs starts a session from a fork seed, its own transcript, or
// a new conversation. env is set above the provider's.
func engineArgs(p *app.Provider, turn *apppb.BridgeTurn, model, system string, appended bool, session string, resumed bool, seed string, env map[string]string) []string {
	// The user's hooks are for their own sessions, not this one.
	settings := providerSettings(p)
	vars, _ := settings["env"].(map[string]string)
	if vars == nil {
		vars = map[string]string{}
	}
	for k, v := range env {
		vars[k] = v
	}
	quietSettings(vars)
	settings["env"] = vars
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
		"--include-partial-messages", "--replay-user-messages",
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
	if seed != "" {
		args = append(args, "--resume", seed, "--fork-session", "--session-id", session)
	} else if resumed {
		args = append(args, "--resume", session)
	} else {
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

// closeAllRuns ends every run, as the Agent closes: none outlives this
// process.
func (a *Agent) closeAllRuns() {
	a.bridgeRuns().CloseAll()
	a.mu.Lock()
	clear(a.retries)
	a.mu.Unlock()
}

// String names a run in errors.
func (r *run) String() string { return fmt.Sprintf("bridge run in %s", r.dir) }

// engineProjects snapshots the folders excluded from history and usage indexing.
func (a *Agent) engineProjects() map[string]bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	_ = a.loadKept()
	folders := make(map[string]bool, len(a.engineFolders)+len(a.kept))
	for _, k := range a.kept {
		folders[filepath.Base(a.keptStore().link(k.ID))] = true
	}
	for folder := range a.engineFolders {
		folders[folder] = true
	}
	return folders
}

var exitQuiet = slices.Concat(quietVars, []string{"DISABLE_ERROR_REPORTING=1", "DISABLE_AUTOUPDATER=1"})

func quietSettings(vars map[string]string) {
	for _, entry := range exitQuiet {
		k, v, _ := strings.Cut(entry, "=")
		vars[k] = v
	}
}

func engineEnv(env []string, dir string) []string {
	env = append(env, engineVars...)
	for _, entry := range exitQuiet {
		k, _, _ := strings.Cut(entry, "=")
		env = slices.DeleteFunc(env, func(e string) bool { return strings.HasPrefix(e, k+"=") })
	}
	// Claude Code's caches, MCP logs among them, go where its temporary
	// files do: the run's own folder, on an Exit in RAM. (macOS keeps them
	// in ~/Library/Caches regardless.)
	env = slices.DeleteFunc(env, func(e string) bool { return strings.HasPrefix(e, "XDG_CACHE_HOME=") })
	return append(append(env, exitQuiet...), "CLAUDE_CODE_TMPDIR="+dir, "TMPDIR="+dir, "XDG_CACHE_HOME="+dir)
}
