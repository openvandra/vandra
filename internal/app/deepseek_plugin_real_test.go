//go:build bridgereal

package app_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/agentplugin"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

// deepseekClaudePlugin sets the environment Claude Code runs in and
// returns a function that starts it as a plugin, the real vandra binary
// serving it, and the DeepSeek provider a turn routes through. The plugin
// keeps its sessions under dir, stable across restarts, so the holders a
// detach leaves running outlive one plugin for the next to adopt.
func deepseekClaudePlugin(t *testing.T) (start func() *agentplugin.Plugin, p *app.Provider) {
	t.Helper()
	key := deepseekKey(t)
	bin := buildVandra(t)
	h := home(t)
	for _, e := range baseEnv(h) {
		k, v, _ := strings.Cut(e, "=")
		t.Setenv(k, v)
	}
	// The container runs as root, where Claude Code allows full access
	// only in a sandbox.
	t.Setenv("IS_SANDBOX", "1")
	dir := filepath.Join(h, "node", "agents", "claude")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	start = func() *agentplugin.Plugin {
		pl, err := agentplugin.Start(context.Background(), "claude", []string{bin, "agent-plugin", "claude"}, agentplugin.Init{Dir: dir})
		if err != nil {
			t.Fatalf("starting the claude plugin: %v", err)
		}
		return pl
	}
	p = &app.Provider{ID: "deepseek", Name: "DeepSeek", Kind: apppb.ProviderKind_PROVIDER_KIND_ENDPOINT,
		BaseURL: deepseekAnthropic, SecretFile: secretFile(t, key), Models: []string{deepseekModel}}
	return start, p
}

// Claude Code run as a plugin and left by a Node stopping for a while goes
// on with its background work through its holder, which outlives the
// plugin's process; the next plugin adopts it across the boundary, is told
// of the turn it begins when that work ends, and follows it.
func TestRealDeepSeekClaudePluginOutlivesANodeRestart(t *testing.T) {
	start, p := deepseekClaudePlugin(t)
	ref := claudeRef(t, p, "sessionpluginrestartaaaaaa")
	c, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()

	first := &said{}
	p1 := start()
	err := p1.Turn(c, ref, app.Prompt{Text: "Use the Agent tool with run_in_background set to true to start one general-purpose subagent " +
		"that runs the shell command `sleep 30 && echo background-done` and reports what it printed. " +
		"Do not wait for it: right after starting it, reply with the single word started. " +
		"When it reports back later, reply with exactly what it printed."}, first)
	if err != nil {
		t.Fatalf("turn: %v\nsaid: %s", err, first.text())
	}
	if first.toolsBegun() == 0 {
		t.Fatalf("started no subagent:\n%s", first.text())
	}
	// Detach, not Close: the holder keeps the subagent running as the
	// plugin's process ends.
	p1.Detach()

	next := start()
	t.Cleanup(next.Close)
	woke := make(chan string, 8)
	next.Woken(func(id string) { woke <- id })
	// As the Node does: follow each turn the plugin reports Claude Code
	// beginning, until one brings what the subagent printed.
	var all strings.Builder
	for n := 2; ; n++ {
		if !next.Awake(ref) {
			select {
			case id := <-woke:
				if id != ref.ID {
					t.Fatalf("woke %q", id)
				}
			case <-c.Done():
				t.Fatalf("the next plugin was not told of a turn bringing the result; woken turns said:\n%s", all.String())
			}
		}
		followed := &said{}
		ref.Turn = fmt.Sprintf("%s/%d", ref.ID, n)
		err := next.FollowWoken(c, ref, followed)
		if errors.Is(err, app.ErrNoTurn) {
			continue
		}
		if err != nil {
			t.Fatalf("following: %v", err)
		}
		all.WriteString(followed.text())
		if strings.Contains(followed.text(), "background-done") {
			return
		}
	}
}

// Claude Code run as a plugin answers another agent's turn through a
// provider (the model bridge), its events streamed back across the plugin
// boundary.
func TestRealDeepSeekClaudePluginServesABridgedTurn(t *testing.T) {
	start, p := deepseekClaudePlugin(t)
	pl := start()
	t.Cleanup(pl.Close)
	c, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	turn := &apppb.BridgeTurn{
		Conversation: "bridgepluginaaaaaaaaaaaaaa",
		Model:        deepseekModel,
		Items: []*apppb.BridgeItem{{Kind: &apppb.BridgeItem_User{
			User: "Reply with exactly the single word BRIDGEOK and nothing else."}}},
	}
	var text, model string
	var stop apppb.BridgeStopReason
	var bridgeErr *apppb.BridgeError
	err := pl.Serve(c, app.BridgeCaller{Node: "node-a"}, p, turn, func(e *apppb.BridgeEvent) error {
		switch k := e.GetKind().(type) {
		case *apppb.BridgeEvent_Model:
			model = k.Model
		case *apppb.BridgeEvent_Text:
			text += k.Text
		case *apppb.BridgeEvent_Stop:
			stop = k.Stop.GetReason()
		case *apppb.BridgeEvent_Error:
			bridgeErr = k.Error
		}
		return nil
	})
	if err != nil || bridgeErr != nil {
		t.Fatalf("serve: %v (bridge error %v)\ntext: %s", err, bridgeErr, text)
	}
	if model == "" {
		t.Fatalf("no model event before the answer; said %q", text)
	}
	if !strings.Contains(text, "BRIDGEOK") {
		t.Fatalf("the bridged turn answered %q", text)
	}
	if stop != apppb.BridgeStopReason_BRIDGE_STOP_REASON_END {
		t.Fatalf("the bridged turn stopped as %v", stop)
	}
}
