package codex

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/internal/bridgeconv"
	"github.com/openvandra/vandra/internal/apppb"
)

// conv, pending and turn belong to the Serve holding the run busy. mu protects closing and waiter registration.
type run struct {
	p       *engineProcess
	dir     string
	thread  string
	model   string
	effort  string
	turn    string
	tools   map[string]string // Codex name to requester's name
	pending map[string]string // call id to Codex name
	msgs    <-chan message
	unsub   func()
	ctx     context.Context
	cancel  context.CancelFunc

	mu        sync.Mutex
	closed    bool
	waiting   int
	waiters   sync.WaitGroup
	closeOnce sync.Once
	settings  string
	windows   *bridgeconv.Windows
	conv      bridgeconv.Conversation
	parking   bridgeconv.Parking
}

func (a *Agent) startRun(ctx context.Context, p *app.Provider, turn *apppb.BridgeTurn) (*run, error) {
	ctx, cancel := context.WithTimeout(ctx, startTimeout)
	defer cancel()
	dir, err := a.engineScratch(bridgePrefix)
	if err != nil {
		return nil, err
	}
	r := &run{dir: dir, pending: map[string]string{}, windows: &a.windows}
	r.ctx, r.cancel = context.WithCancel(context.Background())
	fail := func(err error) (*run, error) { r.close(); return nil, err }
	tools, names, err := engineTools(turn.GetTools())
	if err != nil {
		return fail(&bridgeconv.Refusal{Kind: apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_INVALID, Msg: err.Error()})
	}
	r.tools = names
	r.p, err = a.engineProcess(ctx)
	if err != nil {
		return fail(err)
	}
	var cfg struct {
		Config struct {
			Model string                     `json:"model"`
			MCP   map[string]json.RawMessage `json:"mcp_servers"`
		} `json:"config"`
	}
	if err := r.p.call(ctx, "config/read", map[string]any{"cwd": dir, "includeLayers": false}, &cfg); err != nil {
		return fail(err)
	}
	params := engineThreadParams(dir, tools, cfg.Config.MCP)
	if turn.GetSystem() != "" {
		params["developerInstructions"] = turn.GetSystem()
	}
	withProvider(params, p)
	// A provider's own models are the only ones it may know; Codex's list
	// is of its own sign-in's.
	// A model asked runs as named or not at all; only none asked takes a
	// default: the provider's first, else Codex's configured one.
	var model *nativeModel
	asked := turn.GetModel()
	switch {
	case p != nil && len(p.Models) != 0 && asked == "":
		params["model"] = p.Models[0]
	case p != nil && len(p.Models) != 0:
		if !slices.Contains(p.Models, asked) {
			return fail(bridgeconv.Unlisted("provider "+p.Name, asked))
		}
		params["model"] = asked
	case asked == "":
		model = modelNamed(r.p.models, cfg.Config.Model)
	case p != nil:
		// A provider that lists none is asked for what is named.
		model = modelNamed(r.p.models, asked)
		params["model"] = asked
	default:
		if model = modelNamed(r.p.models, asked); model == nil {
			return fail(bridgeconv.Unlisted("Codex's own sign-in", asked))
		}
		params["model"] = model.Model
	}
	if model != nil {
		for _, e := range model.Efforts {
			if e.Effort == turn.GetEffort() {
				r.effort = e.Effort
			}
		}
	}
	// Codex has no max_tokens setting for app-server turns.
	var started struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
		Model string `json:"model"`
	}
	if err := r.p.call(ctx, "thread/start", params, &started); err != nil {
		var rpcErr *rpcError
		if errors.As(err, &rpcErr) {
			if rpcErr.Code == -32602 || rpcErr.Code == -32600 {
				err = &bridgeconv.Refusal{Kind: apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_INVALID, Msg: err.Error()}
			}
		} else {
			// Without its reply, a started thread has no id to unsubscribe.
			r.p.close()
		}
		return fail(err)
	}
	r.thread, r.model = started.Thread.ID, started.Model
	if r.thread == "" {
		r.p.close()
		return fail(errors.New("codex: thread/start returned no thread"))
	}
	// One Codex turn may span several bridged turns parked on dynamic calls.
	r.msgs, r.unsub = r.p.subscribe(r.thread, "")
	return r, nil
}

func engineThreadParams(dir string, tools []any, servers map[string]json.RawMessage) map[string]any {
	overrides := map[string]any{
		"web_search":                "disabled",
		"tools.update_plan.enabled": false,
		"tools.experimental_request_user_input.enabled": false,
		"skills.include_instructions":                   false,
		"include_permissions_instructions":              false,
		"include_environment_context":                   false,
		"include_environment_context_time":              false,
		"include_apps_instructions":                     false,
		"include_collaboration_mode_instructions":       false,
	}
	for _, feature := range []string{"shell_tool", "view_image", "multi_agent", "apps", "plugins", "image_generation", "memories", "goals", "hooks"} {
		overrides["features."+feature] = false
	}
	for name := range servers {
		overrides["mcp_servers."+name+".enabled"] = false
	}
	return map[string]any{
		"ephemeral": true, "experimentalRawEvents": true, "environments": []any{},
		"cwd": dir, "approvalPolicy": "never", "sandbox": "read-only",
		"dynamicTools": tools, "config": overrides,
	}
}

var engineName = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

func safeEngineName(name string) bool {
	if len(name) == 0 || len(name) > 64 || !engineName.MatchString(name) || name == "mcp" || strings.HasPrefix(name, "mcp__") {
		return false
	}
	// Keep dynamic functions away from Codex's built-ins and namespaces,
	// even when those tools are disabled for this thread.
	switch name {
	case "exec", "exec_command", "write_stdin", "apply_patch", "view_image", "shell", "shell_command", "web_search", "update_plan", "request_user_input",
		"spawn_agent", "send_input", "wait_agent", "close_agent", "resume_agent", "functions", "multi_tool_use", "multi_agent_v1", "web", "image_gen":
		return false
	}
	return true
}

func engineTools(tools []*apppb.BridgeTool) ([]any, map[string]string, error) {
	names := make(map[string]string, len(tools))
	for _, t := range tools {
		if safeEngineName(t.GetName()) {
			if _, exists := names[t.GetName()]; exists {
				return nil, nil, fmt.Errorf("duplicate tool %q", t.GetName())
			}
			names[t.GetName()] = t.GetName()
		}
	}
	out := make([]any, 0, len(tools))
	for i, t := range tools {
		name := t.GetName()
		if !safeEngineName(name) {
			var clean strings.Builder
			for _, c := range name {
				if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' {
					clean.WriteRune(c)
				} else {
					clean.WriteByte('_')
				}
				if clean.Len() >= 48 {
					break
				}
			}
			for n := 0; ; n++ {
				name = fmt.Sprintf("t%d_%d_%s", i, n, clean.String())
				name = name[:min(len(name), 64)]
				if _, exists := names[name]; !exists {
					break
				}
			}
			names[name] = t.GetName()
		}
		var schema map[string]any
		if err := json.Unmarshal([]byte(t.GetSchema()), &schema); err != nil || schema == nil {
			return nil, nil, fmt.Errorf("invalid schema for tool %q", t.GetName())
		}
		out = append(out, map[string]any{"type": "function", "name": name, "description": t.GetDescription(), "inputSchema": schema})
	}
	return out, names, nil
}

func (r *run) give(ctx context.Context, in bridgeconv.Input) error {
	in.FoldMessageIntoAnswers(r.conv.Pending())
	for id, a := range in.Answers {
		r.parking.Deliver(id, a)
	}
	if in.Message == nil {
		return nil
	}
	content := make([]any, 0, len(in.Message))
	for _, part := range in.Message {
		if img := part.Image; img != nil {
			content = append(content, map[string]any{"type": "image", "url": "data:" + img.GetMediaType() + ";base64," + base64.StdEncoding.EncodeToString(img.GetData())})
		} else {
			content = append(content, map[string]any{"type": "text", "text": part.Text, "text_elements": []any{}})
		}
	}
	params := map[string]any{"threadId": r.thread, "input": content}
	if r.effort != "" {
		params["effort"] = r.effort
	}
	var started struct {
		Turn struct {
			ID string `json:"id"`
		} `json:"turn"`
	}
	ctx, cancel := context.WithTimeout(ctx, startTimeout)
	defer cancel()
	stop := context.AfterFunc(r.ctx, cancel)
	defer stop()
	// Completion clears account routing, but a bridge keeps its subscription
	// across turns on its own app-server.
	r.p.mu.Lock()
	if sub := r.p.threads[r.thread]; sub != nil && sub.ch == r.msgs {
		r.p.providers[r.thread] = ""
	}
	r.p.mu.Unlock()
	if err := r.p.call(ctx, "turn/start", params, &started); err != nil {
		return err
	}
	r.turn = started.Turn.ID
	return nil
}

func (r *run) Conv() *bridgeconv.Conversation { return &r.conv }
func (r *run) Alive() bool                    { return r.p != nil && r.p.alive() }
func (r *run) Close()                         { r.close() }

func (r *run) close() {
	r.closeOnce.Do(func() {
		r.mu.Lock()
		r.closed = true
		r.cancel()
		r.mu.Unlock()
		if r.p != nil && r.thread != "" {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			if turn, _ := r.p.activeTurn(r.thread); turn != "" {
				_ = r.p.call(ctx, "turn/interrupt", map[string]any{"threadId": r.thread, "turnId": turn}, nil)
			}
			if r.unsub != nil {
				r.unsub()
			}
			_ = r.p.call(ctx, "thread/unsubscribe", map[string]any{"threadId": r.thread}, nil)
			cancel()
		}
		if r.p != nil {
			r.p.close()
		}
		r.waiters.Wait()
		_ = os.RemoveAll(r.dir)
	})
}
