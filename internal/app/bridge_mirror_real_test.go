//go:build bridgereal

package app_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/app/internal/fakemodel"
)

// recorder keeps the model requests it is given, in order.
type recorder struct {
	mu     sync.Mutex
	reqs   []recorded
	leaked bool
}

type recorded struct {
	body   map[string]any
	header http.Header
}

func (r *recorder) add(body []byte, h http.Header) {
	var m map[string]any
	_ = json.Unmarshal(body, &m)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reqs = append(r.reqs, recorded{body: m, header: h.Clone()})
	r.leaked = r.leaked || bytes.Contains(body, []byte("engine-machine"))
}

// take is what was recorded since the last take: a conversation's own
// requests, with tools, as against the small ones beside them.
func (r *recorder) take() []recorded {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []recorded
	for _, q := range r.reqs {
		if len(asList(q.body["tools"])) > 0 {
			out = append(out, q)
		}
	}
	r.reqs = nil
	return out
}

// TestRealModelSeesTheSameRequestThroughABridge has one Claude Code, and
// one Codex, hold the same conversation, a shell call and its result,
// once with the model directly and once through a bridge to the Claude
// Code of another Node, and compares what the model was asked each time:
// they may differ only by the allowances named, so that a Claude Code
// adding to what it sends fails here.
func TestRealModelSeesTheSameRequestThroughABridge(t *testing.T) {
	bin := buildVandra(t)
	direct, engine := &recorder{}, &recorder{}
	directClaude := fakemodel.NewAnthropic(t, func(r fakemodel.AnthropicRequest) fakemodel.AnthropicReply {
		direct.add(r.Body, r.Header)
		return anthropicScript(r)
	})
	directCodex := fakemodel.NewResponses(t, func(r fakemodel.ResponsesRequest) fakemodel.ResponsesReply {
		direct.add(r.Body, r.Header)
		return responsesScript(r)
	})
	model := fakemodel.NewAnthropic(t, func(r fakemodel.AnthropicRequest) fakemodel.AnthropicReply {
		engine.add(r.Body, r.Header)
		return anthropicScript(r)
	})

	a := startNode(t, bin, "a", 7995, "fake", nil)
	// B's Claude Code signs in as its user's would, by its settings, not
	// an API key in its environment; with B's endpoint, by that.
	bHome := home(t)
	b := &node{bin: bin, dir: filepath.Join(bHome, "vandra"), env: append(baseEnv(bHome), "ANTHROPIC_BASE_URL="+model.URL())}
	config := filepath.Join(bHome, ".claude")
	for path, text := range map[string]string{
		"settings.json": `{"apiKeyHelper": "echo sk-ant-fake"}`,
		// What B's machine has of its own, which no request through it may
		// carry.
		"CLAUDE.md":                    "engine-machine-instructions",
		"skills/engine-skill/SKILL.md": "---\nname: engine-skill\ndescription: engine-machine-skill\n---\nbody",
		"agents/engine-agent.md":       "---\nname: engine-agent\ndescription: engine-machine-agent\n---\nbody",
	} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(config, path)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(config, path), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	b.join(t, a, "node-b")
	b.start(t, 7996, "claude")
	poll(t, 30*time.Second, "A to see node-b online", func() bool {
		out, err := a.run("nodes")
		return err == nil && regexp.MustCompile(`node-b.*online`).MatchString(out)
	})
	endpoint := b.mustIn(t, "sk-ant-fake\n", "providers", "add", "--url", model.URL(), "--dialects", "anthropic.messages",
		"--models", "claude-opus-5-5", "Endpoint")
	own := a.addBridge(t, "node-b", "claude")
	viaEndpoint := a.addBridge(t, "node-b", "claude", endpoint)
	poll(t, 30*time.Second, "A's bridges to be served", func() bool {
		_, err := os.Stat(filepath.Join(a.dir, "bridges.addr"))
		return err == nil
	})

	// The callers run in one place, so that what they say of it is the
	// same both times.
	h := home(t)
	claude := func(t *testing.T, base, key string) {
		cmd := exec.Command("claude", "-p", printSide, "--output-format", "stream-json", "--verbose",
			"--allowedTools", "Bash", "--model", "claude-opus-5-5", "--effort", "high")
		cmd.Dir = h
		cmd.Env = append(baseEnv(h), "ANTHROPIC_BASE_URL="+base, "ANTHROPIC_API_KEY="+key,
			"ANTHROPIC_SMALL_FAST_MODEL=claude-haiku-5-5", "VANDRA_SIDE="+side)
		if out := runAgent(t, cmd); !bytes.Contains(out, []byte(`"result":"done"`)) {
			t.Errorf("Claude Code's tool did not run")
		}
	}
	codex := func(t *testing.T, base, key string) {
		codexHome := filepath.Join(h, ".codex")
		writeCodexConfig(t, codexHome, "bridge", base+"/v1", "VANDRA_BRIDGE_KEY")
		cmd := exec.Command("codex", "exec", "--skip-git-repo-check", "--json", "-s", "danger-full-access", printSide)
		cmd.Dir = h
		cmd.Env = append(baseEnv(h), "CODEX_HOME="+codexHome, "VANDRA_BRIDGE_KEY="+key, "VANDRA_SIDE="+side)
		if out := runAgent(t, cmd); !bytes.Contains(out, []byte(`"text":"done"`)) {
			t.Errorf("Codex's tool did not run")
		}
	}

	claude(t, directClaude.URL(), "sk-ant-fake")
	claudeDirect := direct.take()
	for _, c := range []struct {
		name, bridge string
		allowed      []string
	}{
		{"claude via B's claude", own, claudeAllowed()},
		{"claude via B's claude with B's endpoint", viaEndpoint, claudeAllowed()},
	} {
		t.Run(c.name, func(t *testing.T) {
			base, key := a.bridge(t, c.bridge)
			claude(t, base, key)
			compare(t, claudeDirect, engine.take(), messagesDiff, c.allowed)
		})
	}

	codex(t, directCodex.URL(), "sk-fake")
	codexDirect := direct.take()
	t.Run("codex via B's claude with B's endpoint", func(t *testing.T) {
		base, key := a.bridge(t, viaEndpoint)
		codex(t, base, key)
		compare(t, codexDirect, engine.take(), neutralDiff, codexAllowed)
	})
	if engine.leaked {
		t.Errorf("a request through B carried its machine's own instructions, skills or agents")
	}
}

// compare compares the requests the model was asked directly with those
// it was asked through the bridge, one by one.
func compare(t *testing.T, direct, bridged []recorded, diff func(direct, bridged recorded) []string, allowed []string) {
	t.Helper()
	if len(direct) != len(bridged) || len(direct) == 0 {
		t.Fatalf("%d requests directly, %d through the bridge", len(direct), len(bridged))
	}
	for _, b := range blocksOf(bridged[0].body["messages"]) {
		if text, ok := strings.CutPrefix(b, "system "); ok && strings.Contains(text, `"text":"# Environment\n`) {
			t.Logf("Claude Code's own Environment message: %s", text)
		}
	}
	for i := range direct {
		diffs := diff(direct[i], bridged[i])
		t.Logf("request %d through the bridge, as against directly:\n%s", i, strings.Join(diffs, "\n"))
		for _, d := range diffs {
			if !slices.Contains(allowed, d) {
				t.Errorf("request %d: %s", i, d)
			}
		}
	}
}
