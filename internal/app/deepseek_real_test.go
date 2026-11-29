//go:build bridgereal

package app_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/claude"
	"github.com/Bowl42/vandra/internal/app/codex"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

// These tests run the real agents against a real model, DeepSeek's, and
// run only when DEEPSEEK_API_KEY is set. Claude Code reaches its Messages
// API and Codex its Responses API, directly and through a bridge.

const (
	deepseekAnthropic = "https://api.deepseek.com/anthropic"
	deepseekModel     = "deepseek-flash"
	steerWord         = "PINEAPPLE"
)

func deepseekKey(t *testing.T) string {
	t.Helper()
	key := os.Getenv("DEEPSEEK_API_KEY")
	if key == "" {
		t.Skip("DEEPSEEK_API_KEY is not set")
	}
	return key
}

// secretFile holds key alone, as a provider's.
func secretFile(t *testing.T, key string) string {
	t.Helper()
	f := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(f, []byte(key), 0o600); err != nil {
		t.Fatal(err)
	}
	return f
}

// said is the Output of one turn, keeping what the agent said and the
// tools it began.
type said struct {
	mu    sync.Mutex
	texts map[string]string
	order []string
	tools int
}

func (s *said) Live(l app.Live) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.texts == nil {
		s.texts = map[string]string{}
	}
	switch k := l.Item.GetKind().(type) {
	case *apppb.Item_Agent:
		id := l.Item.GetId()
		if _, ok := s.texts[id]; !ok {
			s.order = append(s.order, id)
		}
		s.texts[id] = k.Agent.GetText()
	case *apppb.Item_ToolCall:
		s.tools++
	}
	return nil
}

func (s *said) text() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var b strings.Builder
	for _, id := range s.order {
		b.WriteString(s.texts[id] + "\n")
	}
	return b.String()
}

func (s *said) toolsBegun() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tools
}

func (*said) Ask(ctx context.Context, r *apppb.Request) (app.Answer, error) {
	<-ctx.Done()
	return app.Answer{}, ctx.Err()
}
func (*said) Bind(string) error                                           { return nil }
func (*said) Applied() error                                              { return nil }
func (*said) Alive()                                                      {}
func (*said) Moved(string) error                                          { return nil }
func (*said) Commands([]*apppb.Command) error                             { return nil }
func (*said) Account(*apppb.AgentAccount, *apppb.AgentRestrictions) error { return nil }
func (*said) Limits([]*apppb.LimitWindow) error                           { return nil }
func (*said) Call(context.Context, string, json.RawMessage) (string, error) {
	return "", errors.New("no tools")
}

type steerer interface {
	Turn(context.Context, app.SessionRef, app.Prompt, app.Output) error
	Steer(context.Context, app.SessionRef, app.Prompt) error
}

const slowTask = "Run the shell command `sleep 20 && echo slept` once, then reply in one short sentence with what it printed."

// steerDuring runs slowTask as a turn and, once its command is under way,
// gives the turn more words: the turn must answer them before it ends.
func steerDuring(t *testing.T, a steerer, ref app.SessionRef) {
	t.Helper()
	c, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	out := &said{}
	done := make(chan error, 1)
	go func() { done <- a.Turn(c, ref, app.Prompt{Text: slowTask}, out) }()
	var early error
	poll(t, 2*time.Minute, "the turn to run its command", func() bool {
		select {
		case early = <-done:
			return true
		default:
			return out.toolsBegun() > 0
		}
	})
	if early != nil || out.toolsBegun() == 0 {
		t.Fatalf("the turn ended before running its command: %v\nsaid: %s", early, out.text())
	}
	more := app.Prompt{Text: "One more thing: end your final reply with the word " + steerWord + "."}
	deadline := time.Now().Add(30 * time.Second)
	for {
		err := a.Steer(c, ref, more)
		if err == nil {
			break
		}
		if !errors.Is(err, app.ErrNoTurn) || time.Now().After(deadline) {
			t.Fatalf("steering: %v", err)
		}
		time.Sleep(200 * time.Millisecond)
	}
	if err := <-done; err != nil {
		t.Fatalf("turn: %v\nsaid: %s", err, out.text())
	}
	if got := out.text(); !strings.Contains(got, steerWord) {
		t.Fatalf("the turn did not answer the words given to it:\n%s", got)
	}
	if err := a.Steer(c, ref, more); !errors.Is(err, app.ErrNoTurn) {
		t.Fatalf("steering an ended turn: %v", err)
	}
}

func deepseekClaude(t *testing.T) (*claude.Agent, *app.Provider) {
	t.Helper()
	key := deepseekKey(t)
	h := home(t)
	for _, e := range baseEnv(h) {
		k, v, _ := strings.Cut(e, "=")
		t.Setenv(k, v)
	}
	// The container runs as root, where Claude Code allows full access
	// only in a sandbox.
	t.Setenv("IS_SANDBOX", "1")
	a, err := claude.New("")
	if err != nil {
		t.Fatal(err)
	}
	a.Holds = filepath.Join(h, "holds")
	if err := os.MkdirAll(a.Holds, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	p := &app.Provider{ID: "deepseek", Name: "DeepSeek", Kind: apppb.ProviderKind_PROVIDER_KIND_ENDPOINT,
		BaseURL: deepseekAnthropic, SecretFile: secretFile(t, key), Models: []string{deepseekModel}}
	return a, p
}

func claudeRef(t *testing.T, p *app.Provider, id string) app.SessionRef {
	return app.SessionRef{ID: id, Cwd: t.TempDir(), Permission: "bypassPermissions", Model: deepseekModel, Provider: p, Turn: id + "/1"}
}

func TestRealDeepSeekSteersClaudeCode(t *testing.T) {
	a, p := deepseekClaude(t)
	steerDuring(t, a, claudeRef(t, p, "sessionsteeraaaaaaaaaaaaaa"))
}

// Claude Code left between turns by a Node stopping for a while goes on
// with its background work; the next Node is told of the turn it begins
// when that work ends, and follows it.
func TestRealDeepSeekClaudeCodeOutlivesANodeRestart(t *testing.T) {
	a, p := deepseekClaude(t)
	ref := claudeRef(t, p, "sessionrestartaaaaaaaaaaaa")
	c, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	first := &said{}
	err := a.Turn(c, ref, app.Prompt{Text: "Use the Agent tool with run_in_background set to true to start one general-purpose subagent " +
		"that runs the shell command `sleep 30 && echo background-done` and reports what it printed. " +
		"Do not wait for it: right after starting it, reply with the single word started. " +
		"When it reports back later, reply with exactly what it printed."}, first)
	if err != nil {
		t.Fatalf("turn: %v\nsaid: %s", err, first.text())
	}
	if first.toolsBegun() == 0 {
		t.Fatalf("started no subagent:\n%s", first.text())
	}
	a.Detach()

	next := &claude.Agent{Command: a.Command, Projects: a.Projects, Sessions: a.Sessions, Holds: a.Holds}
	t.Cleanup(next.Close)
	woke := make(chan string, 8)
	next.Woken(func(id string) { woke <- id })
	// As the Node does: follow each turn Claude Code begins, until one
	// brings what the subagent printed. A subagent may report on the way.
	var all strings.Builder
	for n := 2; ; n++ {
		if !next.Awake(ref) {
			select {
			case id := <-woke:
				if id != ref.ID {
					t.Fatalf("woke %q", id)
				}
			case <-c.Done():
				t.Fatalf("the next Node was not told of a turn bringing the result; woken turns said:\n%s", all.String())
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

// Codex runs against a bridge to node B's Claude Code, which DeepSeek
// answers, and is steered there.
func TestRealDeepSeekSteersCodexThroughABridge(t *testing.T) {
	key := deepseekKey(t)
	bin := buildVandra(t)
	a := startNode(t, bin, "a", 7995, "fake", nil)
	bHome := home(t)
	b := &node{bin: bin, dir: filepath.Join(bHome, "vandra"), env: append(baseEnv(bHome),
		"ANTHROPIC_BASE_URL="+deepseekAnthropic, "ANTHROPIC_AUTH_TOKEN="+key,
		"ANTHROPIC_MODEL="+deepseekModel, "ANTHROPIC_SMALL_FAST_MODEL="+deepseekModel,
	)}
	b.join(t, a, "node-b")
	b.start(t, 7996, "claude")
	poll(t, 30*time.Second, "A to see node-b online", func() bool {
		out, err := a.run("nodes")
		return err == nil && strings.Contains(out, "node-b") && strings.Contains(out, "online")
	})
	base, bridgeKey := a.bridge(t, a.addBridge(t, "node-b", "claude"))

	codexHome := filepath.Join(home(t), ".codex")
	if err := os.MkdirAll(codexHome, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(codexHome, "config.toml"), []byte("model = \""+deepseekModel+"\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	agent := &codex.Agent{Command: "codex", Home: codexHome}
	t.Cleanup(agent.Close)
	p := &app.Provider{ID: "bridge", Name: "Bridge", Kind: apppb.ProviderKind_PROVIDER_KIND_BRIDGE,
		BaseURL: base + "/v1", SecretFile: secretFile(t, bridgeKey)}
	steerDuring(t, agent, app.SessionRef{ID: "s", Cwd: t.TempDir(), Permission: "full", Provider: p, Turn: "s/1"})
}
