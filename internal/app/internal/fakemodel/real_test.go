//go:build bridgereal

package fakemodel_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/fakemodel"
)

func TestRealClaudeRunsAToolAgainstTheFake(t *testing.T) {
	fake := fakemodel.NewAnthropic(t, func(r fakemodel.AnthropicRequest) fakemodel.AnthropicReply {
		if !slices.Contains(r.Tools, "Bash") {
			return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Text("ok")}}
		}
		if len(r.ToolResults()) == 0 {
			return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.ToolUse("toolu_1", "Bash", map[string]string{"command": "echo bridges-smoke", "description": "Echo"})}}
		}
		return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Text("done")}}
	})
	defer func() { t.Logf("paths: %v; unhandled: %v", fake.Paths(), fake.Unhandled()) }()
	home := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	// Root cannot use bypassPermissions; allow the one tool explicitly.
	cmd := exec.CommandContext(ctx, "claude", "-p", "say hi", "--output-format", "stream-json", "--verbose", "--allowedTools", "Bash")
	cmd.Dir = home
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + home, "CLAUDE_CONFIG_DIR=" + filepath.Join(home, ".claude"),
		"ANTHROPIC_BASE_URL=" + fake.URL(), "ANTHROPIC_API_KEY=sk-ant-fake", "ANTHROPIC_MODEL=claude-fake", "ANTHROPIC_SMALL_FAST_MODEL=claude-fake",
		"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "DISABLE_AUTOUPDATER=1", "DISABLE_TELEMETRY=1", "DISABLE_ERROR_REPORTING=1",
	}
	output := runAgent(t, cmd)
	var finalResult string
	for _, line := range bytes.Split(output, []byte{'\n'}) {
		var event struct{ Type, Result string }
		if json.Unmarshal(line, &event) == nil && event.Type == "result" {
			finalResult = event.Result
		}
	}
	if finalResult != "done" {
		t.Fatalf("final result %q:\n%s", finalResult, output)
	}
	for _, request := range fake.Requests() {
		for _, result := range request.ToolResults() {
			if strings.Contains(string(result.Content), "bridges-smoke") {
				return
			}
		}
	}
	t.Fatalf("no tool result reached the fake:\n%s", output)
}

func TestRealCodexRunsAToolAgainstTheFake(t *testing.T) {
	fake := fakemodel.NewResponses(t, func(r fakemodel.ResponsesRequest) fakemodel.ResponsesReply {
		if len(r.FunctionOutputs()) == 0 {
			return fakemodel.ResponsesReply{Items: []json.RawMessage{fakemodel.FunctionCall("call_1", "exec_command", map[string]string{"cmd": "echo bridges-smoke"})}}
		}
		return fakemodel.ResponsesReply{Items: []json.RawMessage{fakemodel.OutputText("done")}}
	})
	defer func() { t.Logf("paths: %v; unhandled: %v", fake.Paths(), fake.Unhandled()) }()
	// Codex refuses helper binaries under the system temporary directory.
	codexHome, err := os.MkdirTemp(os.Getenv("HOME"), "codex-home-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(codexHome) })
	config := fmt.Sprintf("model = \"fake-model\"\nmodel_provider = \"fake\"\n[model_providers.fake]\nname = \"Fake\"\nbase_url = %q\nwire_api = \"responses\"\n", fake.URL()+"/v1")
	if err := os.WriteFile(filepath.Join(codexHome, "config.toml"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "codex", "exec", "--skip-git-repo-check", "--json", "-s", "danger-full-access", "say hi")
	cmd.Dir = home
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "CODEX_HOME=" + codexHome}
	output := runAgent(t, cmd)
	var done bool
	for _, line := range bytes.Split(output, []byte{'\n'}) {
		var event struct {
			Type string
			Item struct{ Text string }
		}
		if json.Unmarshal(line, &event) == nil && event.Type == "item.completed" && event.Item.Text == "done" {
			done = true
		}
	}
	if !done {
		t.Fatalf("no done event:\n%s", output)
	}
	for _, request := range fake.Requests() {
		for _, result := range request.FunctionOutputs() {
			if strings.Contains(result, "bridges-smoke") {
				return
			}
		}
	}
	t.Fatalf("no function output reached the fake:\n%s", output)
}

type agentOutput struct{ bytes.Buffer }

func (b *agentOutput) Write(p []byte) (int, error) {
	n := len(p)
	_, _ = b.Buffer.Write(p[:min(n, (4<<20)-b.Len())])
	return n, nil
}

func runAgent(t *testing.T, cmd *exec.Cmd) []byte {
	t.Helper()
	var output agentOutput
	cmd.Stdout, cmd.Stderr = &output, &output
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Run(); err != nil {
		t.Fatalf("%s: %v\n%s", cmd.Args[0], err, output.Bytes())
	}
	return output.Bytes()
}
