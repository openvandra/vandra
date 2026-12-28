package pi

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
)

const (
	// readyWait bounds how long pi takes to start and load the extension.
	readyWait = 60 * time.Second
	// abortWait bounds how long pi takes to stop once asked to.
	abortWait = 30 * time.Second
)

// turn is one pi process at work on a session for the Node.
type turn struct {
	p          *process
	out        app.Output
	config     turnConfig
	configFile string
	mcp        *mcpBridge
	// path is the session's file.
	path string
	live streaming
	// activity is the tools' output and the retries pi tells as it runs.
	activity activity

	readyOnce sync.Once
	ready     chan struct{}
	settled   chan bool
	asks      sync.WaitGroup
	// failure is what the last reply of the model's said went wrong.
	failure  string
	answered map[string]bool
}

// Turn runs one turn of s on prompt.
func (a *Agent) Turn(ctx context.Context, s app.SessionRef, prompt app.Prompt, out app.Output) error {
	msg, err := promptCommand(prompt)
	if err != nil {
		return err
	}
	err = a.run(ctx, s, out, func(ctx context.Context, t *turn) (bool, error) {
		if err := a.acknowledge(s, out); err != nil {
			return false, err
		}
		out.Submitted()
		data, err := t.p.call(ctx, "prompt", msg)
		if err != nil {
			return false, err
		}
		var r struct {
			Disposition string `json:"disposition"`
		}
		_ = json.Unmarshal(data, &r)
		// An extension's command may answer it without a run.
		return r.Disposition != "handled", nil
	})
	a.ended(ctx, s, err)
	return err
}

// ExecutionReceipts: a turn's receipt is drawn for it and kept beside its
// process's holder.
func (a *Agent) ExecutionReceipts() {}

// promptCommand gives pi the prompt's text, with the pictures it looks at
// as such and other files named by their paths.
func promptCommand(p app.Prompt) (map[string]any, error) {
	images := []map[string]string{}
	for _, f := range p.Files {
		if !looked(f) {
			continue
		}
		b, err := os.ReadFile(f.Path)
		if err != nil {
			return nil, err
		}
		images = append(images, map[string]string{"type": "image", "data": base64.StdEncoding.EncodeToString(b), "mimeType": f.MediaType})
	}
	return map[string]any{"message": p.Told(looked), "images": images}, nil
}

func looked(f app.File) bool {
	switch f.MediaType {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return true
	}
	return false
}

// run starts pi on s, has act ask it for something and, if act says that
// starts a run, waits for pi to settle. Cancelling ctx stops the run.
func (a *Agent) run(ctx context.Context, s app.SessionRef, out app.Output, act func(context.Context, *turn) (bool, error)) (result error) {
	lvl := level(s)
	if !slices.ContainsFunc(a.Permissions(), func(l *apppb.PermissionLevel) bool { return l.GetId() == lvl }) {
		return fmt.Errorf("pi: no permission level %q", lvl)
	}
	if strings.HasPrefix(s.Model, "-") {
		return errors.New("pi: a model ID cannot start with a dash")
	}
	config := newTurnConfig(lvl, s.Tools)
	mcp := startMCPBridge(ctx, s.Cwd, s.MCPServers)
	defer mcp.close()
	config.Tools = append(config.Tools, mcp.tools()...)
	var model string
	config.Provider, model = providerFor(s.Provider, s.Model)
	configFile, err := config.writeConfigFile(a.Holds)
	if err != nil {
		return err
	}
	removeConfig := true
	defer func() {
		if removeConfig {
			_ = os.Remove(configFile)
		}
	}()
	env := []string{"VANDRA_PI_FILE=" + configFile}
	args, forkAt, err := a.sessionArgs(s)
	if err != nil {
		return err
	}
	args = append(args, "-e", a.Extension)
	if model != "" {
		args = append(args, "--model", model)
	}
	if s.Effort != "" {
		args = append(args, "--thinking", s.Effort)
	}
	if lvl == levelReadOnly {
		args = append(args, "--tools", "read,grep,find,ls,"+toolPrefix+"*")
	}
	out.Alive()
	p, err := a.startHeld(ctx, s, args, env)
	if err != nil {
		return err
	}
	removeConfig = false
	t := &turn{p: p, out: out, config: config, configFile: configFile, mcp: mcp, ready: make(chan struct{}), settled: make(chan bool, 1)}
	looping := make(chan struct{})
	go func() {
		defer close(looping)
		t.loop(ctx)
	}()
	defer func() {
		if errors.Is(context.Cause(ctx), app.ErrDetached) {
			result = app.ErrDetached
		}
		t.finish(ctx, looping, result)
	}()

	select {
	case <-t.ready:
	case <-p.done:
		return p.err
	case <-ctx.Done():
		return context.Cause(ctx)
	case <-time.After(readyWait):
		return errors.New("pi did not load Vandra's extension")
	}
	if forkAt != "" {
		data, err := p.call(ctx, "fork", map[string]any{"entryId": forkAt})
		if err != nil {
			return err
		}
		var r struct {
			Cancelled bool `json:"cancelled"`
		}
		if json.Unmarshal(data, &r) == nil && r.Cancelled {
			return errors.New("pi: an extension refused the fork")
		}
	}
	data, err := p.call(ctx, "get_state", nil)
	if err != nil {
		return err
	}
	var state struct {
		Model       json.RawMessage `json:"model"`
		SessionID   string          `json:"sessionId"`
		SessionFile string          `json:"sessionFile"`
	}
	if err := json.Unmarshal(data, &state); err != nil {
		return err
	}
	if len(state.Model) == 0 || string(state.Model) == "null" {
		return ErrNoModel
	}
	// pi names the model's context window here, for the models whose
	// provider the prices do not cover, so a session's fill still shows.
	var picked struct {
		Provider      string `json:"provider"`
		ID            string `json:"id"`
		ContextWindow int64  `json:"contextWindow"`
	}
	if json.Unmarshal(state.Model, &picked) == nil {
		a.learnWindow(picked.Provider, picked.ID, picked.ContextWindow)
	}
	if state.SessionID == "" || state.SessionFile == "" {
		return errors.New("pi keeps no file of the session")
	}
	a.remember(state.SessionID, state.SessionFile)
	t.path = state.SessionFile
	if state.SessionID != s.Native {
		if err := out.Bind(state.SessionID); err != nil {
			return err
		}
	}
	a.setLive(s.ID, p)
	defer a.setLive(s.ID, nil)
	if err := out.Applied(); err != nil {
		return err
	}
	if list, err := commands(ctx, p); err == nil {
		_ = out.Commands(list)
	}

	kept := keptTurn{
		Config:     turnConfig{Token: config.Token, Level: config.Level},
		Path:       t.path,
		ConfigFile: configFile,
	}
	if mcp != nil {
		kept.Cwd = s.Cwd
		kept.MCPServers = s.MCPServers
		kept.MCPTools = mcp.toolNames()
	}
	tag, _ := json.Marshal(kept)
	if err := p.h.SetTag(tag); err != nil {
		return err
	}
	if err := p.h.Mark(); err != nil {
		return err
	}
	settles, err := act(ctx, t)
	if err != nil || !settles {
		return err
	}
	return t.follow(ctx, looping)
}

func (t *turn) follow(ctx context.Context, looping <-chan struct{}) error {
	p := t.p
	select {
	case aborted := <-t.settled:
		if !aborted && t.failure != "" {
			return errors.New(t.failure)
		}
		return nil
	case <-p.done:
		<-looping
		select {
		case aborted := <-t.settled:
			if !aborted && t.failure != "" {
				return errors.New(t.failure)
			}
			return nil
		default:
		}
		if p.h != nil {
			if _, err := p.h.Exit(); err != nil {
				return app.ErrLostTrack
			}
		}
		return p.err
	case <-ctx.Done():
		if errors.Is(context.Cause(ctx), app.ErrDetached) {
			return app.ErrDetached
		}
		stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), abortWait)
		defer cancel()
		if _, err := p.call(stopCtx, "abort", nil); err == nil {
			select {
			case <-t.settled:
			case <-p.done:
			case <-stopCtx.Done():
			}
		}
		return context.Cause(ctx)
	}
}

// loop takes pi's events until it ends.
func (t *turn) loop(ctx context.Context) {
	tick := time.NewTicker(liveEvery)
	defer tick.Stop()
	for {
		select {
		case r := <-t.p.events:
			t.handle(ctx, r)
		case <-tick.C:
			t.activity.flush(t.out)
		case <-t.p.done:
			for {
				select {
				case r := <-t.p.events:
					t.handle(ctx, r)
				default:
					return
				}
			}
		}
	}
}

func (t *turn) handle(ctx context.Context, r record) {
	t.out.Alive()
	switch r.Type {
	case "extension_ui_request":
		var q uiRequest
		if json.Unmarshal(r.raw, &q) != nil {
			return
		}
		var n struct {
			Kind string `json:"notifyType"`
		}
		if q.Method == "notify" && q.Message != "" && json.Unmarshal(r.raw, &n) == nil {
			notified(q, n.Kind, t.out)
		}
		if q.dialog() && !t.answered[q.ID] {
			t.asks.Add(1)
			go func() {
				defer t.asks.Done()
				t.answer(ctx, q)
			}()
		} else if t.ready != nil && t.isReady(q) {
			t.readyOnce.Do(func() { close(t.ready) })
		}
	case "response":
		if !r.Success {
			t.failure = r.Error
		}
		select {
		case t.settled <- false:
		default:
		}
	case "agent_settled":
		var e struct {
			Aborted bool `json:"aborted"`
		}
		_ = json.Unmarshal(r.raw, &e)
		select {
		case t.settled <- e.Aborted:
		default:
		}
	case "agent_start":
		t.failure = ""
	case "message_end":
		var e struct {
			Message message `json:"message"`
		}
		if json.Unmarshal(r.raw, &e) == nil && e.Message.Role == "assistant" {
			t.failure = ""
			if e.Message.StopReason == "error" {
				t.failure = cmp.Or(e.Message.ErrorMessage, "the model failed")
			}
		}
		t.live.event(r, t.out)
	case "message_start", "message_update", "tool_execution_start":
		t.live.event(r, t.out)
	case "compaction_start", "compaction_end":
		t.compaction(r)
	case "tool_execution_update", "tool_execution_end", "auto_retry_start", "auto_retry_end":
		t.activity.event(r, t.out)
	}
}

// commands lists what pi offers in the session: its extensions'
// commands, prompt templates and skills.
func commands(ctx context.Context, p *process) ([]*apppb.Command, error) {
	data, err := p.call(ctx, "get_commands", nil)
	if err != nil {
		return nil, err
	}
	var r struct {
		Commands []struct {
			Name        string `json:"name"`
			Description string `json:"description"`
		} `json:"commands"`
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, err
	}
	list := []*apppb.Command{}
	for _, c := range r.Commands {
		if c.Name != "" && len(list) < maxCommands {
			list = append(list, &apppb.Command{Name: truncate(c.Name, maxTitle), Description: truncate(c.Description, maxTitle)})
		}
	}
	return list, nil
}

// maxCommands bounds the commands reported.
const maxCommands = 256

func (a *Agent) setLive(session string, p *process) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if p == nil {
		delete(a.live, session)
		return
	}
	if a.live == nil {
		a.live = map[string]*process{}
	}
	a.live[session] = p
}

// Steer gives the running turn of s more of the user's words, which pi
// takes once the tools it is running finish.
func (a *Agent) Steer(ctx context.Context, s app.SessionRef, prompt app.Prompt) error {
	a.mu.Lock()
	p := a.live[s.ID]
	a.mu.Unlock()
	if p == nil {
		return app.ErrNoTurn
	}
	msg, err := promptCommand(prompt)
	if err != nil {
		return err
	}
	_, err = p.call(ctx, "steer", msg)
	return err
}

// Compact has pi summarize s's context, as a turn of its own.
func (a *Agent) Compact(ctx context.Context, s app.SessionRef, out app.Output) error {
	return a.CompactWithInstructions(ctx, s, out, "")
}

func (a *Agent) CompactWithInstructions(ctx context.Context, s app.SessionRef, out app.Output, instructions string) error {
	if s.Native == "" {
		return errors.New("pi: nothing to compact yet")
	}
	return a.run(ctx, s, out, func(ctx context.Context, t *turn) (bool, error) {
		var fields map[string]any
		if instructions != "" {
			fields = map[string]any{"customInstructions": instructions}
		}
		_, err := t.p.call(ctx, "compact", fields)
		return false, err
	})
}

// Processes gives the process id of each pi running a turn now, by
// session id: pi runs one only for a turn.
func (a *Agent) Processes(context.Context) (map[string]app.Process, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := map[string]app.Process{}
	for id, p := range a.live {
		switch {
		case p.h != nil:
			out[id] = app.Process{Pid: p.h.Pid}
		case p.cmd != nil && p.cmd.Process != nil:
			out[id] = app.Process{Pid: p.cmd.Process.Pid}
		}
	}
	return out, nil
}
