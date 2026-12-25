//go:build bridgereal

package app_test

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/keywire/go/state/sqlitestore"
	"github.com/openvandra/vandra/internal/app/internal/fakemodel"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
	_ "modernc.org/sqlite"
)

// side is what the requester's tool prints: only the requester's machine
// has it, so seeing it shows the tool ran there and not where the model is.
const side = "requester-side"

// TestRealBridgesBetweenNodes runs two Nodes, as two machines would: B's
// Claude Code and Codex, whose sign-ins reach the (fake) model, answer;
// A's Claude Code and Codex use them through A's bridges, their tools
// running on A. B also bridges its own agents to themselves.
func TestRealBridgesBetweenNodes(t *testing.T) {
	bin := buildVandra(t)
	claudeModel := fakemodel.NewAnthropic(t, anthropicScript)
	codexModel := fakemodel.NewResponses(t, responsesScript)
	defer func() {
		t.Logf("anthropic: %v unhandled %v", claudeModel.Paths(), claudeModel.Unhandled())
		t.Logf("responses: %v unhandled %v", codexModel.Paths(), codexModel.Unhandled())
	}()

	// A offers no model of its own: everything it gets comes from B.
	a := startNode(t, bin, "a", 7985, "fake", nil)
	bHome := home(t)
	codexHome := filepath.Join(bHome, ".codex")
	writeCodexConfig(t, codexHome, "fake", codexModel.URL()+"/v1", "")
	if err := os.WriteFile(filepath.Join(codexHome, "auth.json"), []byte(`{"OPENAI_API_KEY":"sk-fake"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	b := &node{bin: bin, dir: filepath.Join(bHome, "vandra"), env: append(baseEnv(bHome),
		"ANTHROPIC_BASE_URL="+claudeModel.URL(), "ANTHROPIC_API_KEY=sk-ant-fake",
		"ANTHROPIC_MODEL=claude-fake", "ANTHROPIC_SMALL_FAST_MODEL=claude-fake",
		"CODEX_HOME="+codexHome,
		"PATH="+codexEnginePath(t, codexModel.URL()+"/v1")+":"+os.Getenv("PATH"),
	)}
	b.join(t, a, "node-b")
	b.start(t, 7986, "claude,codex")
	poll(t, 30*time.Second, "A to see node-b online", func() bool {
		out, err := a.run("nodes")
		return err == nil && regexp.MustCompile(`node-b.*online`).MatchString(out)
	})

	toClaude := a.addBridge(t, "node-b", "claude")
	toCodex := a.addBridge(t, "node-b", "codex")
	if again := a.addBridge(t, "node-b", "claude"); again != toClaude {
		t.Fatalf("a second bridge to B's claude: %s, not %s", again, toClaude)
	}
	if status := a.post(t, a.addBridge(t, "node-b", "nobody")); status != http.StatusForbidden {
		t.Fatalf("a bridge to an agent B does not have answered %d", status)
	}

	// B also has another provider, whose models are its own: bridged with
	// it, B's agents answer through it rather than their own sign-ins.
	secondClaude := fakemodel.NewAnthropic(t, secondAnthropic)
	secondCodex := fakemodel.NewResponses(t, secondResponses)
	second := b.mustIn(t, secondKey+"\n", "providers", "add", "--url", secondClaude.URL(),
		"--base", "openai.responses="+secondCodex.URL()+"/v1", "--dialects", "anthropic.messages,openai.responses", "--models", secondModel, "Second")
	toClaudeSecond := a.addBridge(t, "node-b", "claude", second)
	toCodexSecond := a.addBridge(t, "node-b", "codex", second)

	look := "look at the picture " + writePicture(t)
	cases := []struct {
		name   string
		client func(t *testing.T, base, key, prompt string) string
		via    *node
		bridge string
		prompt string
		want   string
	}{
		{"claude via B's claude", runClaude, a, toClaude, printSide, "done"},
		{"codex via B's codex", runCodex, a, toCodex, printSide, "done"},
		{"claude via B's codex", runClaude, a, toCodex, printSide, "done"},
		{"codex via B's claude", runCodex, a, toClaude, printSide, "done"},
		{"claude via its own Node", runClaude, b, b.addBridge(t, "self", "claude"), printSide, "done"},
		{"codex via its own Node", runCodex, b, b.addBridge(t, "self", "codex"), printSide, "done"},
		// The requester's tools show the model pictures too.
		{"claude's picture via B's codex", runClaude, a, toCodex, look, "done"},
		{"codex's picture via B's claude", runCodex, a, toClaude, look, "done"},
		{"claude via B's codex with B's provider", runClaude, a, toCodexSecond, printSide, "done second"},
		{"codex via B's claude with B's provider", runCodex, a, toClaudeSecond, printSide, "done second"},
		{"claude via its own Node with its provider", runClaude, b, b.addBridge(t, "self", "claude", second), printSide, "done second"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			base, key := c.via.bridge(t, c.bridge)
			if got := c.client(t, base, key, c.prompt); got != c.want {
				t.Fatalf("the agent ended with %q", got)
			}
		})
	}
}

const (
	secondModel = "second-model"
	secondKey   = "sk-second-fake-key"
)

// secondAnthropic is the model behind B's other provider: the same as
// B's own, but asked for its own model with its own key, and saying so.
func secondAnthropic(r fakemodel.AnthropicRequest) fakemodel.AnthropicReply {
	reply := anthropicScript(r)
	if len(r.Tools) == 0 {
		return reply
	}
	if r.Model != secondModel || !shown(r.Header, secondKey) {
		return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Text("asked for " + r.Model + " without the key")}}
	}
	for i, b := range reply.Blocks {
		if b.Type == "text" && b.Text == "done" {
			reply.Blocks[i] = fakemodel.Text("done second")
		}
	}
	return reply
}

func secondResponses(r fakemodel.ResponsesRequest) fakemodel.ResponsesReply {
	reply := responsesScript(r)
	if len(r.Tools) == 0 {
		return reply
	}
	if r.Model != secondModel || !shown(r.Header, secondKey) {
		return fakemodel.ResponsesReply{Items: []json.RawMessage{fakemodel.OutputText("asked for " + r.Model + " without the key")}}
	}
	for i, item := range reply.Items {
		if bytes.Equal(item, fakemodel.OutputText("done")) {
			reply.Items[i] = fakemodel.OutputText("done second")
		}
	}
	return reply
}

func shown(h http.Header, key string) bool {
	return h.Get("x-api-key") == key || h.Get("Authorization") == "Bearer "+key
}

const printSide = "print the side"

var picturePath = regexp.MustCompile(`look at the picture (/[^\s"\\]+\.png)`)

// anthropicScript is the model behind B's Claude Code: asked with the
// requester's shell tool, it runs it once and says done if the output came
// back; asked to look at a picture, it reads it with the requester's tool
// and says done if the picture came back. Claude Code's own small requests
// get a plain answer.
func anthropicScript(r fakemodel.AnthropicRequest) fakemodel.AnthropicReply {
	if m := picturePath.FindSubmatch(r.Body); m != nil {
		results := r.ToolResults()
		if len(results) == 0 {
			if tool, args := imageTool(r.Tools, string(m[1])); tool != "" {
				return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.ToolUse("toolu_look", tool, args)}, StopReason: "tool_use"}
			}
			return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Text("ok")}}
		}
		for _, res := range results {
			if bytes.Contains(res.Content, []byte(`"type":"image"`)) {
				return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Text("done")}}
			}
		}
		return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Text("the picture was lost")}}
	}
	tool, args := shellTool(r.Tools)
	if tool == "" {
		return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Text("ok")}}
	}
	results := r.ToolResults()
	if len(results) == 0 {
		return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.ToolUse("toolu_side", tool, args)}, StopReason: "tool_use"}
	}
	for _, res := range results {
		if strings.Contains(string(res.Content), side) {
			return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Text("done")}}
		}
	}
	return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Text("the tool's output was lost")}}
}

// responsesScript is the same model behind B's Codex.
func responsesScript(r fakemodel.ResponsesRequest) fakemodel.ResponsesReply {
	if m := picturePath.FindSubmatch(r.Body); m != nil {
		if len(r.FunctionOutputs()) == 0 {
			if tool, args := imageTool(r.Tools, string(m[1])); tool != "" {
				return fakemodel.ResponsesReply{Items: []json.RawMessage{fakemodel.FunctionCall("call_look", tool, args)}}
			}
			return fakemodel.ResponsesReply{Items: []json.RawMessage{fakemodel.OutputText("ok")}}
		}
		if bytes.Contains(r.Body, []byte(`"input_image"`)) {
			return fakemodel.ResponsesReply{Items: []json.RawMessage{fakemodel.OutputText("done")}}
		}
		return fakemodel.ResponsesReply{Items: []json.RawMessage{fakemodel.OutputText("the picture was lost")}}
	}
	tool, args := shellTool(r.Tools)
	if tool == "" {
		return fakemodel.ResponsesReply{Items: []json.RawMessage{fakemodel.OutputText("ok")}}
	}
	outputs := r.FunctionOutputs()
	if len(outputs) == 0 {
		return fakemodel.ResponsesReply{Items: []json.RawMessage{fakemodel.FunctionCall("call_side", tool, args)}}
	}
	for _, o := range outputs {
		if strings.Contains(o, side) {
			return fakemodel.ResponsesReply{Items: []json.RawMessage{fakemodel.OutputText("done")}}
		}
	}
	return fakemodel.ResponsesReply{Items: []json.RawMessage{fakemodel.OutputText("the tool's output was lost")}}
}

// shellTool finds the requester's shell among the tools the engine offers
// the model, under whatever name the engine gave it.
func shellTool(tools []string) (string, map[string]string) {
	for _, name := range tools {
		switch {
		case name == "Bash" || strings.HasSuffix(name, "__Bash"):
			return name, map[string]string{"command": "echo $VANDRA_SIDE", "description": "Print the side"}
		case strings.HasSuffix(name, "exec_command"):
			return name, map[string]string{"cmd": "echo $VANDRA_SIDE"}
		}
	}
	return "", nil
}

// imageTool finds the requester's tool that shows the model a picture file.
func imageTool(tools []string, path string) (string, map[string]string) {
	for _, name := range tools {
		switch {
		case name == "Read" || strings.HasSuffix(name, "__Read"):
			return name, map[string]string{"file_path": path}
		case strings.HasSuffix(name, "view_image"):
			return name, map[string]string{"path": path}
		}
	}
	return "", nil
}

// writePicture writes a small picture for the requester's tools to read.
func writePicture(t *testing.T) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	for i := range img.Pix {
		img.Pix[i] = byte(i * 7)
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home(t), "picture.png")
	if err := os.WriteFile(path, b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func buildVandra(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "vandra")
	cmd := exec.Command("go", "build", "-o", bin, "../../cmd/vandra")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	return bin
}

// home is a throwaway home directory. Codex refuses one under the system
// temporary directory.
func home(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp(os.Getenv("HOME"), "bridges-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func baseEnv(home string) []string {
	return []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + home, "CLAUDE_CONFIG_DIR=" + filepath.Join(home, ".claude"),
		"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "DISABLE_AUTOUPDATER=1", "DISABLE_TELEMETRY=1", "DISABLE_ERROR_REPORTING=1",
	}
}

func writeCodexConfig(t *testing.T, dir, provider, base, keyVar string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	config := fmt.Sprintf("model = \"fake-model\"\nmodel_provider = %q\n[model_providers.%s]\nname = \"Test\"\nbase_url = %q\nwire_api = \"responses\"\n", provider, provider, base)
	if keyVar != "" {
		config += fmt.Sprintf("env_key = %q\n", keyVar)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
}

type node struct {
	bin, dir string
	env      []string
}

func startNode(t *testing.T, bin, name string, port int, agents string, env []string) *node {
	t.Helper()
	h := home(t)
	n := &node{bin: bin, dir: filepath.Join(h, "vandra"), env: append(baseEnv(h), env...)}
	n.start(t, port, agents)
	return n
}

func (n *node) start(t *testing.T, port int, agents string) {
	t.Helper()
	cmd := exec.Command(n.bin, "node", "--dir", n.dir, "--listen", fmt.Sprintf("127.0.0.1:%d", port), "--lan",
		"--agents", agents, "--log", filepath.Join(n.dir, "node.log"))
	cmd.Env = n.env
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	t.Cleanup(func() {
		_ = cmd.Process.Signal(os.Interrupt)
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
		if t.Failed() {
			log, _ := os.ReadFile(filepath.Join(n.dir, "node.log"))
			t.Logf("%s output:\n%s\nlog:\n%s", n.dir, out.String(), tailOf(log, 8000))
		}
	})
	poll(t, 20*time.Second, "the Node to start", func() bool { _, err := n.run("nodes"); return err == nil })
}

func tailOf(b []byte, n int) []byte { return b[max(0, len(b)-n):] }

func (n *node) run(args ...string) (string, error) { return n.runIn("", args...) }

// runIn runs vandra with args, stdin as its input.
func (n *node) runIn(stdin string, args ...string) (string, error) {
	// Flags go before the arguments, after the command and its verb.
	i := 1
	if len(args) > 1 && slices.Contains([]string{"allow", "deny", "add"}, args[1]) {
		i = 2
	}
	full := append(append(slices.Clone(args[:i]), "--dir", n.dir), args[i:]...)
	cmd := exec.Command(n.bin, full...)
	cmd.Env, cmd.Stdin = n.env, strings.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (n *node) must(t *testing.T, args ...string) string {
	t.Helper()
	return n.mustIn(t, "", args...)
}

func (n *node) mustIn(t *testing.T, stdin string, args ...string) string {
	t.Helper()
	out, err := n.runIn(stdin, args...)
	if err != nil {
		t.Fatalf("vandra %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(out)
}

var (
	lanInvite = regexp.MustCompile(`http://(?:[0-9]+\.){3}[0-9]+:[0-9]+/#/networks/\S+`)
	joinCode  = regexp.MustCompile(`^(?:Code: ([0-9]+)|code ([0-9]+)$)`)
)

// join has n join the Network of owner, approved there as a user would.
func (n *node) join(t *testing.T, owner *node, name string) {
	t.Helper()
	var link string
	for _, l := range lanInvite.FindAllString(owner.must(t, "pair"), -1) {
		if !strings.Contains(l, "//127.") {
			link = l
			break
		}
	}
	if link == "" {
		t.Fatal("no LAN invite")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, n.bin, "join", "--dir", n.dir, "--name", name, link)
	cmd.Env = n.env
	pr, pw := io.Pipe()
	cmd.Stdout, cmd.Stderr = pw, pw
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var out strings.Builder
	codes := make(chan string, 1)
	go func() {
		s := bufio.NewScanner(pr)
		for s.Scan() {
			mu.Lock()
			out.WriteString(s.Text() + "\n")
			mu.Unlock()
			if m := joinCode.FindStringSubmatch(s.Text()); m != nil {
				select {
				case codes <- m[1] + m[2]:
				default:
				}
			}
		}
	}()
	select {
	case code := <-codes:
		owner.must(t, "pair", "allow", code)
	case <-ctx.Done():
		t.Fatal("join reported no code")
	}
	err := cmd.Wait()
	_ = pw.Close()
	if err != nil {
		mu.Lock()
		defer mu.Unlock()
		t.Fatalf("join: %v\n%s", err, out.String())
	}
}

func (n *node) addBridge(t *testing.T, to, agent string, provider ...string) string {
	t.Helper()
	return n.must(t, append([]string{"bridges", "add", to, agent}, provider...)...)
}

// bridge is where an agent finds bridge id, and the key it shows.
func (n *node) bridge(t *testing.T, id string) (string, string) {
	t.Helper()
	addr, err := os.ReadFile(filepath.Join(n.dir, "bridges.addr"))
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+filepath.Join(n.dir, "node.db")+"?_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)&_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store, err := sqlitestore.Open(context.Background(), db, sqlitestore.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	p := &apppb.Provider{}
	if err := store.Update(context.Background(), func(tx state.StoreTx) error {
		row, ok, err := tx.Get("providers", id)
		if err != nil {
			return err
		}
		if !ok || row.Deleted {
			return fmt.Errorf("no provider %s", id)
		}
		return proto.Unmarshal(row.Data, p)
	}); err != nil {
		t.Fatal(err)
	}
	if p.GetKeyVersion() == "" {
		t.Fatalf("bridge %s has no key version", id)
	}
	key, err := os.ReadFile(filepath.Join(n.dir, "secrets", id+"."+p.GetKeyVersion()))
	if err != nil {
		t.Fatal(err)
	}
	return "http://" + strings.TrimSpace(string(addr)) + "/bridges/" + id, string(key)
}

// post asks bridge id a minimal question and returns the status.
func (n *node) post(t *testing.T, id string) int {
	t.Helper()
	base, key := n.bridge(t, id)
	body := `{"model":"claude-fake","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`
	req, _ := http.NewRequest(http.MethodPost, base+"/v1/messages", strings.NewReader(body))
	req.Header.Set("x-api-key", key)
	req.Header.Set("anthropic-version", "2023-06-01")
	req.Header.Set("content-type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, res.Body)
	_ = res.Body.Close()
	return res.StatusCode
}

// runClaude runs a Claude Code that knows the bridge only as its API, and
// returns its final result.
func runClaude(t *testing.T, base, key, prompt string) string {
	h := home(t)
	cmd := exec.Command("claude", "-p", prompt, "--output-format", "stream-json", "--verbose", "--allowedTools", "Bash,Read")
	cmd.Dir = h
	cmd.Env = append(baseEnv(h), "ANTHROPIC_BASE_URL="+base, "ANTHROPIC_API_KEY="+key,
		"ANTHROPIC_MODEL=claude-fake", "ANTHROPIC_SMALL_FAST_MODEL=claude-fake", "VANDRA_SIDE="+side)
	var result string
	for _, line := range bytes.Split(runAgent(t, cmd), []byte{'\n'}) {
		var e struct{ Type, Result string }
		if json.Unmarshal(line, &e) == nil && e.Type == "result" {
			result = e.Result
		}
	}
	return result
}

// runCodex runs a Codex that knows the bridge only as a model provider, and
// returns its last message.
func runCodex(t *testing.T, base, key, prompt string) string {
	h := home(t)
	codexHome := filepath.Join(h, ".codex")
	writeCodexConfig(t, codexHome, "bridge", base+"/v1", "VANDRA_BRIDGE_KEY")
	cmd := exec.Command("codex", "exec", "--skip-git-repo-check", "--json", "-s", "danger-full-access", prompt)
	cmd.Dir = h
	cmd.Env = append(baseEnv(h), "CODEX_HOME="+codexHome, "VANDRA_BRIDGE_KEY="+key, "VANDRA_SIDE="+side)
	var last string
	for _, line := range bytes.Split(runAgent(t, cmd), []byte{'\n'}) {
		var e struct {
			Type string
			Item struct{ Type, Text string }
		}
		if json.Unmarshal(line, &e) == nil && e.Type == "item.completed" && e.Item.Type == "agent_message" {
			last = e.Item.Text
		}
	}
	return last
}

func runAgent(t *testing.T, cmd *exec.Cmd) []byte {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, cmd.Path, cmd.Args[1:]...)
	c.Dir, c.Env, c.Stdin = cmd.Dir, cmd.Env, nil
	c.WaitDelay = 5 * time.Second
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("%s: %v\n%s", cmd.Args[0], err, tailOf(out, 8000))
	}
	t.Logf("%s:\n%s", cmd.Args[0], tailOf(out, 3000))
	return out
}

func poll(t *testing.T, d time.Duration, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("waited %s for %s", d, what)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// codexEnginePath uses native file auth with a fake HTTP provider, independent
// of the Exit configuration overrides under test.
func codexEnginePath(t *testing.T, base string) string {
	t.Helper()
	binary, err := exec.LookPath("codex")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
	provider := `model_providers.fixture={name="Fixture",base_url=` + strconv.Quote(base) + `,wire_api="responses",requires_openai_auth=true}`
	wrapper := "#!/bin/sh\nexec " + quote(binary) + " \"$@\" -c " + quote(`model_provider="fixture"`) + " -c " + quote(provider) + " -c " + quote(`model="fake-model"`) + " -c " + quote("chatgpt_base_url="+strconv.Quote(base)) + "\n"
	if err := os.WriteFile(filepath.Join(dir, "codex"), []byte(wrapper), 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}
