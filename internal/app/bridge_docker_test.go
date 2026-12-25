//go:build bridgedocker

package app_test

// The parts scripts/test-bridge.sh runs in its containers, each machine of
// a Network or not: the fake model APIs, a device asking a Node, and an
// agent using one of its Node's bridges. Each says what it saw on lines
// starting "bridge: ", for the script to check.

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/internal/fakemodel"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

// hostTool prints the machine the requester's tool runs on.
const hostTool = "echo host=$(cat /etc/hostname)"

// hello asks the models for a plain answer, with no tool.
const hello = "say hello"

var toolHost = regexp.MustCompile(`host=([a-z][a-z0-9-]*)`)

func say(s string) fakemodel.AnthropicReply {
	return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Text(s)}}
}

// TestBridgeModels serves, at BRIDGE_MODELS, the fake Messages APIs of an
// agent's own sign-in (/own) and of an endpoint provider that wants the key
// BRIDGE_PROVIDER_KEY (/provider), and the fake Responses API of Codex's
// own sign-in (/codex), until stopped. The answers name which one answered,
// the machine that asked and the one the requester's tool ran on.
func TestBridgeModels(t *testing.T) {
	addr := os.Getenv("BRIDGE_MODELS")
	if addr == "" {
		t.Skip("not the models' container")
	}
	key := os.Getenv("BRIDGE_PROVIDER_KEY")
	fakes := map[string]string{
		"own":      fakemodel.NewAnthropic(t, anthropicAs("own", "")).URL(),
		"provider": fakemodel.NewAnthropic(t, anthropicAs("provider", key)).URL(),
		"codex":    fakemodel.NewResponses(t, codexAs("codex")).URL(),
	}
	mux := http.NewServeMux()
	for name, base := range fakes {
		target, _ := url.Parse(base)
		proxy := httputil.NewSingleHostReverseProxy(target)
		proxy.FlushInterval = -1
		mux.Handle("/"+name+"/", http.StripPrefix("/"+name, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ip, _, _ := net.SplitHostPort(r.RemoteAddr)
			fmt.Printf("bridge: model %s %s %s from %s\n", name, r.Method, r.URL.Path, ip)
			proxy.ServeHTTP(w, r)
		})))
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() { <-ctx.Done(); _ = srv.Close() }()
	fmt.Println("bridge: models ready")
	if err := srv.Serve(l); !errors.Is(err, http.ErrServerClosed) {
		t.Fatal(err)
	}
}

// toolCalls numbers the calls the fake models make: a real model's call
// ids are unique within a conversation, and engines rely on it.
var toolCalls atomic.Uint64

func toolCallID(prefix string) string {
	return prefix + "_" + strconv.FormatUint(toolCalls.Add(1), 10)
}

// caller is the machine that sent a model request, as the proxy saw it.
func caller(h http.Header) string { return h.Get("X-Forwarded-For") }

func shows(h http.Header, key string) bool {
	return h.Get("x-api-key") == key || h.Get("Authorization") == "Bearer "+key
}

// anthropicAs answers as name, if key is set only requests showing it:
// with the requester's shell, it has it print its machine, then says done.
func anthropicAs(name, key string) func(fakemodel.AnthropicRequest) fakemodel.AnthropicReply {
	return func(r fakemodel.AnthropicRequest) fakemodel.AnthropicReply {
		if err := borrowSettings(r.Body); err != "" {
			return say(err)
		}
		if bytes.Contains(r.Body, []byte("fail borrow")) {
			return fakemodel.AnthropicReply{Status: 403, Message: "synthetic lender rejection"}
		}
		if key != "" && !shows(r.Header, key) {
			return say(name + " was asked without its key")
		}
		if bytes.Contains(r.Body, []byte(hello)) {
			return say("hello from " + name + " via " + caller(r.Header))
		}
		tool := shellNamed(r.Tools)
		if tool == "" {
			return say("ok")
		}
		results := r.ToolResults()
		if len(results) == 0 {
			return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.ToolUse(toolCallID("toolu_host"), tool, shellArgs(tool))}, StopReason: "tool_use"}
		}
		for _, res := range results {
			if m := toolHost.FindSubmatch(res.Content); m != nil {
				return say(fmt.Sprintf("done %s via %s on %s", name, caller(r.Header), m[1]))
			}
		}
		return say("the tool's output was lost")
	}
}

func codexAs(name string) func(fakemodel.ResponsesRequest) fakemodel.ResponsesReply {
	text := func(s string) fakemodel.ResponsesReply {
		return fakemodel.ResponsesReply{Items: []json.RawMessage{fakemodel.OutputText(s)}}
	}
	return func(r fakemodel.ResponsesRequest) fakemodel.ResponsesReply {
		if err := borrowSettings(r.Body); err != "" {
			return text(err)
		}
		if bytes.Contains(r.Body, []byte(hello)) {
			return text("hello from " + name + " via " + caller(r.Header))
		}
		tool := shellNamed(r.Tools)
		if tool == "" {
			fmt.Printf("bridge: no shell offered among %q\n", r.Tools)
			return text("ok")
		}
		outputs := r.FunctionOutputs()
		if len(outputs) == 0 {
			return fakemodel.ResponsesReply{Items: []json.RawMessage{r.ToolCall(toolCallID("call_host"), tool, shellArgs(tool))}}
		}
		for _, o := range outputs {
			if m := toolHost.FindStringSubmatch(o); m != nil {
				return text(fmt.Sprintf("done %s via %s on %s", name, caller(r.Header), m[1]))
			}
		}
		fmt.Printf("bridge: code runner output %q\n", outputs)
		return text("the tool's output was lost")
	}
}

// shellNamed is the requester's shell among the tools, under whatever name
// the engine gave it.
func shellNamed(tools []string) string {
	for _, name := range tools {
		if name == "exec" || strings.HasSuffix(name, "_exec") || strings.HasSuffix(name, "::exec") {
			return name
		}
	}
	for _, name := range tools {
		if name == "bash" || strings.HasSuffix(name, "__bash") || strings.HasSuffix(name, "::bash") || name == "Bash" || strings.HasSuffix(name, "::Bash") || strings.HasSuffix(name, "__Bash") || strings.HasSuffix(name, "exec_command") {
			return name
		}
	}
	return ""
}

func shellArgs(tool string) map[string]string {
	hostTool := hostTool
	// A run's own marker, scanned for where the tool's output may persist.
	if mark := os.Getenv("EXIT_MARK"); mark != "" {
		hostTool += " " + mark
	}
	if tool == "exec" || strings.HasSuffix(tool, "_exec") || strings.HasSuffix(tool, "::exec") {
		args, _ := json.Marshal(map[string]string{"cmd": hostTool})
		return map[string]string{"input": "text(await tools.exec_command(" + string(args) + "))"}
	}
	if strings.HasSuffix(tool, "exec_command") {
		return map[string]string{"cmd": hostTool}
	}
	return map[string]string{"command": hostTool, "description": "Print the machine"}
}

// TestBridgeDevice is a device of a Network, its pairing saved by pair-dial
// at BRIDGE_STATE, doing BRIDGE_DO:
//   - "nodes" lists its Network's Nodes;
//   - "engines" asks Node BRIDGE_TO for "bridge.engines", failing if the
//     answer holds any of the comma-separated BRIDGE_SECRETS;
//   - "bridge" asks Node BRIDGE_TO for "bridge.open" to agent
//     BRIDGE_ENGINE on Node BRIDGE_NODE, with its provider BRIDGE_PROVIDER;
//   - "turn" opens the bridge channel to Node BRIDGE_TO.
//
// BRIDGE_TO is dialed at the WebSocket URL BRIDGE_URL, its key found in the
// roster saved at BRIDGE_ROSTER, another device's, if set. What the Node refuses is said, not failed.
func TestBridgeDevice(t *testing.T) {
	do := os.Getenv("BRIDGE_DO")
	if do == "" {
		t.Skip("not a device")
	}
	n, roster := openDevice(t, os.Getenv("BRIDGE_STATE"))
	defer func() { _ = n.Close() }()
	if do == "nodes" {
		for _, o := range roster.Owners() {
			fmt.Printf("bridge: node %s %s\n", o.Name, o.Node)
		}
		return
	}
	if other := os.Getenv("BRIDGE_ROSTER"); other != "" {
		n2, r2 := openDevice(t, other)
		_ = n2.Close()
		roster = r2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cl, err := dialNode(ctx, n, roster, os.Getenv("BRIDGE_TO"), os.Getenv("BRIDGE_URL"))
	if err != nil {
		fmt.Println("bridge: error", err)
		return
	}
	switch do {
	case "engines":
		b, err := cl.Query(ctx, "bridge.engines", nil)
		if err != nil {
			fmt.Println("bridge: error", err)
			return
		}
		for _, secret := range strings.Split(os.Getenv("BRIDGE_SECRETS"), ",") {
			if secret != "" && bytes.Contains(b, []byte(secret)) {
				t.Fatal("bridge.engines shows a secret")
			}
		}
		got := &apppb.Engines{}
		if err := proto.Unmarshal(b, got); err != nil {
			t.Fatal(err)
		}
		line, err := protojson.Marshal(got)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Println("bridge: engines", string(line))
	case "bridge":
		args, _ := proto.Marshal(&apppb.OpenBridge{Node: os.Getenv("BRIDGE_NODE"), Engine: os.Getenv("BRIDGE_ENGINE"), EngineProvider: os.Getenv("BRIDGE_PROVIDER")})
		var cmdID [16]byte
		_, _ = rand.Read(cmdID[:])
		b, err := cl.CommandResult(ctx, cmdID, "bridge.open", args)
		if err != nil {
			fmt.Println("bridge: error", err)
			return
		}
		got := &apppb.BridgeOpened{}
		if err := proto.Unmarshal(b, got); err != nil {
			t.Fatal(err)
		}
		fmt.Println("bridge: provider", got.GetProvider())
	case "turn":
		head, _ := proto.Marshal(&apppb.EngineOpen{Agent: "claude"})
		ch, err := cl.OpenChannel(ctx, "bridge.turn", head)
		if err == nil {
			_, err = ch.Recv(ctx)
		}
		fmt.Println("bridge: error", err)
	default:
		t.Fatalf("no BRIDGE_DO %q", do)
	}
}

// openDevice opens the device pair-dial saved at path.
func openDevice(t *testing.T, path string) (*keywire.Network, *keywire.Roster) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var d struct {
		Keypair keywire.Keypair   `json:"keypair"`
		Network keywire.NetworkID `json:"network"`
		Records [][]byte          `json:"records"`
	}
	if err := json.Unmarshal(b, &d); err != nil {
		t.Fatal(err)
	}
	store := keywire.MemoryRosterStore()
	if err := store.Save(d.Records); err != nil {
		t.Fatal(err)
	}
	roster, err := keywire.OpenRoster(d.Network, store, time.Now, app.Domain)
	if err != nil {
		t.Fatal(err)
	}
	mem, err := state.NewMemStore(state.DefaultMemLimits())
	if err != nil {
		t.Fatal(err)
	}
	st, err := state.Open(context.Background(), state.Options{Store: mem})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	n, err := keywire.New(keywire.Config{Domain: app.Domain, App: "vandra", Passive: true, Extensions: []keywire.Extension{st.Extension()}, Network: d.Network, Keypair: d.Keypair, Limits: keywire.DefaultLimits(), Roster: roster})
	if err != nil {
		t.Fatal(err)
	}
	return n, roster
}

// dialNode verifies the Node serves Vandra state at its WebSocket URL.
func dialNode(ctx context.Context, n *keywire.Network, roster *keywire.Roster, name, url string) (*state.Client, error) {
	for _, o := range roster.Owners() {
		if o.Name != name {
			continue
		}
		err := n.Connect(ctx, url, o.NoiseKey)
		if err != nil {
			return nil, fmt.Errorf("%s does not admit this device: %w", name, err)
		}
		cl, err := state.NewClient(state.ForPeer(n, o.NoiseKey), state.ClientOptions{})
		if err != nil {
			return nil, err
		}
		if _, err := cl.Info(ctx); err != nil {
			return nil, err
		}
		return cl, nil
	}
	return nil, fmt.Errorf("no Node %s in the roster", name)
}

// TestBridgeAgent has a requester, BRIDGE_AGENT ("codex", "claude", "pi", or
// "post" or "revoked" for a bare request), use bridge BRIDGE_ID of the Node whose
// directory is BRIDGE_DIR, and says how it ended.
func TestBridgeAgent(t *testing.T) {
	agent := os.Getenv("BRIDGE_AGENT")
	if agent == "" {
		t.Skip("not a requester")
	}
	dir, id := os.Getenv("BRIDGE_DIR"), os.Getenv("BRIDGE_ID")
	addr, err := os.ReadFile(filepath.Join(dir, "bridges.addr"))
	if err != nil {
		t.Fatal(err)
	}
	// A key is kept as <id>.<version>, the version its row names.
	files, err := filepath.Glob(filepath.Join(dir, "secrets", id+".*"))
	if err != nil || len(files) != 1 {
		t.Fatalf("bridge %s's key: %d files, %v", id, len(files), err)
	}
	key, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	base := "http://" + strings.TrimSpace(string(addr)) + "/bridges/" + id
	prompt := borrowPrompt(os.Getenv("BRIDGE_MODEL")) + " [borrow-effort:medium]"
	switch agent {
	case "codex":
		fmt.Println("bridge: answer", requesterCodex(t, base, string(key), prompt))
	case "pi":
		fmt.Println("bridge: answer", requesterPi(t, base, string(key), prompt))
	case "claude":
		fmt.Println("bridge: answer", requesterClaude(t, base, string(key), prompt))
	case "post", "revoked":
		if agent == "revoked" {
			// Keep the original caller's key in memory across removal. A new
			// caller can no longer load it once the provider has been pruned.
			fmt.Println("bridge: ready")
			deadline := time.Now().Add(15 * time.Second)
			for {
				_, err := os.Stat(files[0])
				if errors.Is(err, os.ErrNotExist) {
					break
				}
				if err != nil {
					t.Fatal(err)
				}
				if time.Now().After(deadline) {
					t.Fatal("bridge key was not removed")
				}
				time.Sleep(100 * time.Millisecond)
			}
		}
		body := `{"model":"claude-fake","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`
		req, _ := http.NewRequest(http.MethodPost, base+"/v1/messages", strings.NewReader(body))
		req.Header.Set("x-api-key", string(key))
		req.Header.Set("anthropic-version", "2023-06-01")
		req.Header.Set("content-type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, res.Body)
		_ = res.Body.Close()
		fmt.Println("bridge: status", res.StatusCode)
	default:
		t.Fatalf("no BRIDGE_AGENT %q", agent)
	}
}

// requestedModel is the model a requester asks the bridge for: the one
// BRIDGE_MODEL names, which the answering side must list, or fallback.
func requestedModel(fallback string) string {
	return cmp.Or(os.Getenv("BRIDGE_MODEL"), fallback)
}

// requesterHome is a throwaway home; Codex refuses one under the system
// temporary directory.
func requesterHome(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp(os.Getenv("HOME"), "requester-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func requesterEnv(home string) []string {
	return []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "CLAUDE_CONFIG_DIR=" + filepath.Join(home, ".claude"),
		"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "DISABLE_AUTOUPDATER=1", "DISABLE_TELEMETRY=1", "DISABLE_ERROR_REPORTING=1"}
}

func requesterCodex(t *testing.T, base, key, prompt string) string {
	h := requesterHome(t)
	codexHome := filepath.Join(h, ".codex")
	config := fmt.Sprintf("model = %q\nmodel_reasoning_effort = \"medium\"\nmodel_provider = \"bridge\"\n[model_providers.bridge]\nname = \"Bridge\"\nbase_url = %q\nwire_api = \"responses\"\nenv_key = \"VANDRA_BRIDGE_KEY\"\n", requestedModel("fake-model"), base+"/v1")
	if err := os.MkdirAll(codexHome, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(codexHome, "config.toml"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	out := runRequester(t, h, append(requesterEnv(h), "CODEX_HOME="+codexHome, "VANDRA_BRIDGE_KEY="+key),
		"codex", "exec", "--skip-git-repo-check", "--json", "-s", "danger-full-access", prompt)
	var last string
	for _, line := range bytes.Split(out, []byte{'\n'}) {
		var e struct {
			Type string
			Item struct{ Type, Text string }
		}
		if json.Unmarshal(line, &e) == nil && e.Type == "item.completed" && e.Item.Type == "agent_message" {
			last = e.Item.Text
		}
	}
	if last == "" {
		t.Fatalf("codex returned no answer:\n%s", out[max(0, len(out)-8000):])
	}
	return last
}

func requesterClaude(t *testing.T, base, key, prompt string) string {
	h := requesterHome(t)
	out := runRequester(t, h, append(requesterEnv(h), "ANTHROPIC_BASE_URL="+base, "ANTHROPIC_API_KEY="+key,
		"ANTHROPIC_MODEL="+requestedModel("claude-fake"), "ANTHROPIC_SMALL_FAST_MODEL="+requestedModel("claude-fake")),
		"claude", "-p", prompt, "--output-format", "stream-json", "--verbose", "--effort", "medium", "--allowedTools", "Bash")
	var result string
	for _, line := range bytes.Split(out, []byte{'\n'}) {
		var e struct{ Type, Result string }
		if json.Unmarshal(line, &e) == nil && e.Type == "result" {
			result = e.Result
		}
	}
	return result
}

func runRequester(t *testing.T, dir string, env []string, name string, args ...string) []byte {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, name, args...)
	c.Dir, c.Env = dir, env
	c.WaitDelay = 5 * time.Second
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("%s: %v\n%s", name, err, out[max(0, len(out)-8000):])
	}
	return out
}

func requesterPi(t *testing.T, base, key, prompt string) string {
	h := requesterHome(t)
	models, _ := json.Marshal(map[string]any{"providers": map[string]any{"bridge": map[string]any{
		"baseUrl": base + "/v1", "api": "openai-responses", "apiKey": key,
		"models": []any{map[string]any{"id": requestedModel("claude-fake"), "name": "Bridge", "reasoning": true, "contextWindow": 200000, "maxTokens": 8192}},
	}}})
	if err := os.WriteFile(filepath.Join(h, "models.json"), models, 0o600); err != nil {
		t.Fatal(err)
	}
	out := runRequester(t, h, append(requesterEnv(h), "PI_CODING_AGENT_DIR="+h),
		"pi", "--mode", "json", "--print", "--no-session", "--offline", "--no-extensions", "--thinking", "medium", "--provider", "bridge", "--model", requestedModel("claude-fake"), prompt)
	var last string
	for _, line := range bytes.Split(out, []byte{'\n'}) {
		var e struct {
			Type    string
			Message struct {
				Role, ErrorMessage string
				Content            []struct{ Type, Text string }
			}
		}
		if json.Unmarshal(line, &e) != nil || e.Type != "message_end" || e.Message.Role != "assistant" {
			continue
		}
		if e.Message.ErrorMessage != "" {
			t.Fatalf("pi: %s", e.Message.ErrorMessage)
		}
		for _, part := range e.Message.Content {
			if part.Type == "text" {
				last = part.Text
			}
		}
	}
	if last == "" {
		t.Fatalf("pi returned no answer: %s", out)
	}
	return last
}

var borrowModel = regexp.MustCompile(`\[borrow-model:([^\]]+)\]`)

func borrowPrompt(model string) string {
	if model == "" {
		return "print the machine"
	}
	return "print the machine [borrow-model:" + model + "]"
}

func borrowSettings(body []byte) string {
	match := borrowModel.FindSubmatch(body)
	if match == nil {
		return ""
	}
	var request struct {
		Model        string
		Reasoning    struct{ Effort string }
		OutputConfig struct{ Effort string } `json:"output_config"`
	}
	if err := json.Unmarshal(body, &request); err != nil {
		return err.Error()
	}
	if request.Model != string(match[1]) {
		return "borrow changed model to " + request.Model
	}
	if bytes.Contains(body, []byte("[borrow-effort:medium]")) && cmp.Or(request.Reasoning.Effort, request.OutputConfig.Effort) != "medium" {
		return "borrow lost medium effort"
	}
	return ""
}
