package pi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"strings"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/internal/agentprocess"
)

type keptTurn struct {
	Config     turnConfig      `json:"config"`
	Path       string          `json:"path"`
	ConfigFile string          `json:"configFile,omitempty"`
	Cwd        string          `json:"cwd,omitempty"`
	MCPServers []app.MCPServer `json:"mcpServers,omitempty"`
	MCPTools   []string        `json:"mcpTools,omitempty"`
}

func adopt(h *agentprocess.Held) *process {
	return &process{h: h, stderr: &tail{}, events: make(chan record, maxEvents), done: make(chan struct{}), waiting: map[string]chan record{}}
}

func (a *Agent) startHeld(ctx context.Context, s app.SessionRef, args, env []string) (*process, error) {
	socket, err := a.socket(s.ID)
	if err != nil {
		return nil, err
	}
	if err := endLeftover(ctx, socket); err != nil {
		return nil, err
	}
	// A new pi answers for no execution an earlier one had.
	if err := agentprocess.ClearReceipt(socket); err != nil {
		return nil, err
	}
	h, err := agentprocess.Hold(ctx, a.Holder, agentprocess.Spec{Socket: socket, Name: a.Command, Args: append([]string{"--mode", "rpc"}, args...), Env: append(os.Environ(), env...), Dir: s.Cwd})
	if err != nil {
		return nil, err
	}
	p := adopt(h)
	go p.read(h.Output())
	return p, nil
}

// Reattach replays the held turn, then follows pi's live events.
func (a *Agent) Reattach(ctx context.Context, s app.SessionRef, out app.Output) (result error) {
	socket, err := a.socket(s.ID)
	if err != nil {
		return err
	}
	// Only the execution the turn was acknowledged with is the turn's; a
	// pi running another is left alone.
	if err := held(socket, s); err != nil {
		return err
	}
	if s.Receipt != "" {
		defer func() { a.ended(ctx, s, result) }()
	}
	h, err := agentprocess.Attach(ctx, socket)
	if errors.Is(err, agentprocess.ErrNotHeld) {
		return app.ErrNoTurn
	}
	if err != nil {
		return err
	}
	var k keptTurn
	started, answered := sentBefore(h.Input)
	if h.Lost {
		endHeld(ctx, h)
		return errors.New("pi: the held turn exceeded its replay limit")
	}
	if !started || json.Unmarshal(h.Tag, &k) != nil || k.Path == "" {
		endHeld(ctx, h)
		return app.ErrNoTurn
	}
	// In the turn it was given, it answers for it before anything else.
	if err := vouch(s, out); err != nil {
		h.Release()
		return err
	}
	p := adopt(h)
	for _, line := range bytes.Split(h.Input, []byte("\n")) {
		var cmd struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(line, &cmd)
		n, _ := strconv.Atoi(strings.TrimPrefix(cmd.ID, "v"))
		p.next = max(p.next, n)
	}
	var mcp *mcpBridge
	if len(k.MCPServers) > 0 && len(k.MCPTools) > 0 {
		mcp = startMCPBridgeAllowed(ctx, k.Cwd, k.MCPServers, k.MCPTools)
		defer mcp.close()
	}
	t := &turn{p: p, out: out, config: k.Config, configFile: k.ConfigFile, mcp: mcp, path: k.Path, settled: make(chan bool, 1), answered: answered}
	a.setLive(s.ID, p)
	defer a.setLive(s.ID, nil)
	looping := make(chan struct{})
	go func() { defer close(looping); t.loop(ctx) }()
	go p.read(h.Output())
	defer func() { t.finish(ctx, looping, result) }()
	return t.follow(ctx, looping)
}

func sentBefore(input []byte) (bool, map[string]bool) {
	started := false
	answered := map[string]bool{}
	r := bufio.NewScanner(bytes.NewReader(input))
	r.Buffer(nil, maxRecord)
	for r.Scan() {
		var cmd struct {
			Type string `json:"type"`
			ID   string `json:"id"`
		}
		if json.Unmarshal(r.Bytes(), &cmd) != nil {
			continue
		}
		switch cmd.Type {
		case "prompt", "compact":
			started = true
		case "extension_ui_response":
			answered[cmd.ID] = true
		}
	}
	return started, answered
}

func (t *turn) finish(ctx context.Context, looping <-chan struct{}, result error) {
	if errors.Is(context.Cause(ctx), app.ErrDetached) || errors.Is(result, app.ErrLostTrack) {
		t.p.h.Release()
	} else {
		t.p.stop()
		if t.configFile != "" {
			_ = os.Remove(t.configFile)
		}
	}
	<-looping
	t.asks.Wait()
}
