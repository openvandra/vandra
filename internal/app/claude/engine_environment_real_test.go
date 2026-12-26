//go:build bridgereal

package claude

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/app/internal/fakemodel"
	"github.com/openvandra/vandra/internal/apppb"
)

// The requester sends its own environment as text. Check what reaches the
// model, including anything Claude Code adds on its own after --resume.
func TestRealEngineRequesterEnvironment(t *testing.T) {
	const remote = "# Environment\nYou have been invoked in the following environment:\n - Primary working directory: /workspace/Remote Project\n - Is a git repository: true\n - Platform: darwin\n - Shell: zsh\n - OS Version: Darwin 25.0.0"
	for _, tc := range []struct {
		name, system, environment string
	}{
		{"different_platform", sdkLine + "\n\nREQUESTER_SYSTEM", remote},
		{"missing_directory", "REQUESTER_SYSTEM", ""},
		{"system_only", "REQUESTER_SYSTEM\n\n# Environment\n - Platform: darwin\n - Shell: zsh", ""},
		{"git_parent", "REQUESTER_SYSTEM", remote},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model := fakemodel.NewAnthropic(t, func(fakemodel.AnthropicRequest) fakemodel.AnthropicReply {
				return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Text("ok")}}
			})
			a := nativeRealEngine(t, model.URL())
			a.EngineOnly = true
			private := []string{a.Engine}
			if tc.name == "git_parent" {
				private = append(private, privateRepository(t, filepath.Dir(a.Engine))...)
			}
			turn := &apppb.BridgeTurn{Conversation: "environment", Model: "claude-fake", System: tc.system,
				Items: []*apppb.BridgeItem{user("Read note.txt in the current directory.")}}
			if tc.environment != "" {
				turn.Items = append(turn.Items, user(tc.environment))
			}
			requests := 0
			ask := func(stage string) modelRead {
				t.Helper()
				if got := nativeServe(t, a, callerA, turn); got.text != "ok" || got.native == nil {
					t.Fatalf("%s: no answer or checkpoint", stage)
				}
				reqs := requestsWith(model, "REQUESTER_SYSTEM")
				requests++
				if len(reqs) != requests {
					t.Fatalf("%s: got %d requests with the requester prompt, want %d", stage, len(reqs), requests)
				}
				body := reqs[len(reqs)-1].Body
				for _, marker := range private {
					if bytes.Contains(body, []byte(marker)) {
						t.Errorf("%s: engine path or repository metadata reached the model", stage)
					}
				}
				reads := modelReads(t, model, "REQUESTER_SYSTEM")
				read := reads[len(reads)-1]
				text := read.system + strings.Join(read.messages, "\n")
				// Claude Code requires a platform label even for a location-free baseline.
				text = strings.ReplaceAll(text, "Platform: see requester context", "")
				for _, field := range []string{"working directory:", "Platform:", "OS Version:", "Shell:", "Is a git repository:", "Environment update", "No response requested."} {
					if strings.Count(text, field) != strings.Count(tc.system+tc.environment, field) {
						t.Errorf("%s: unexpected %q in model input", stage, field)
					}
				}
				for _, want := range []string{tc.environment, strings.TrimPrefix(tc.system, sdkLine+"\n\n")} {
					if !strings.Contains(text, strings.ReplaceAll(want, "\n", `\n`)) {
						t.Errorf("%s: requester context lost", stage)
					}
				}
				return read
			}
			first := ask("first")
			turn.Items = append(turn.Items, assistant("ok"), user("continue"))
			live := ask("live")
			assertCachedPrefix(t, first, live, len(first.messages))
			a.closeAllRuns()
			turn.Items = append(turn.Items, assistant("ok"), user("again"))
			resumed := ask("checkpoint")
			assertCachedPrefix(t, live, resumed, len(live.messages))
			a.closeAllRuns()
			turn.Native = nil
			turn.Items[len(turn.Items)-1] = user("another branch")
			fork := ask("history fork")
			assertCachedPrefix(t, live, fork, len(live.messages))
			turn.Items = []*apppb.BridgeItem{user("Summary of the previous conversation.")}
			if tc.environment != "" {
				turn.Items = append(turn.Items, user(tc.environment))
			}
			summary := ask("compacted")
			turn.Items = append(turn.Items, assistant("ok"), user("continue from summary"))
			assertCachedPrefix(t, summary, ask("after compaction"), len(summary.messages))
		})
	}
}

// Only the real run reaches the configured endpoint. Its authentication
// failure must survive the Exit's filtering of process diagnostics.
func TestRealEngineOpeningPreservesAuthFailure(t *testing.T) {
	model := fakemodel.NewAnthropic(t, func(fakemodel.AnthropicRequest) fakemodel.AnthropicReply {
		return fakemodel.AnthropicReply{Status: 401, Message: "Invalid API key"}
	})
	a := newRealEngine(t, model.URL())
	// Surface the first 401 without waiting through the CLI's network retries.
	t.Setenv("CLAUDE_CODE_MAX_RETRIES", "0")
	a.EngineOnly = true
	turn := &apppb.BridgeTurn{Model: "claude-fake", System: "AUTH_CHECK", Items: []*apppb.BridgeItem{user("check login")}}
	got := serve(t, a, turn)
	if got.err.GetKind() != apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_AUTH {
		t.Fatalf("got %v, want an authentication error", got.err.GetKind())
	}
	reqs := requestsWith(model, "AUTH_CHECK")
	if len(reqs) == 0 {
		t.Fatal("real run never reached the configured endpoint")
	}
	for _, req := range reqs {
		if !bytes.Contains(req.Body, []byte("check login")) {
			t.Fatal("a probe reached the configured endpoint")
		}
	}
}

// Exercise ancestor discovery even on minimal Exit images. With git installed
// give the CLI a real log entry and a distinct untracked file to discover.
func privateRepository(t *testing.T, root string) []string {
	t.Helper()
	const branch = "private-branch"
	const subject = "private-commit-marker"
	const name = "private-filename.txt"
	if _, err := exec.LookPath("git"); err != nil {
		git := filepath.Join(root, ".git")
		for _, dir := range []string{"objects", "refs/heads"} {
			if err := os.MkdirAll(filepath.Join(git, dir), 0700); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(git, "HEAD"), []byte("ref: refs/heads/"+branch+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		return []string{branch}
	}
	git := func(input string, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = root
		cmd.Stdin = strings.NewReader(input)
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("git %s: %v", args[0], err)
		}
		return strings.TrimSpace(string(out))
	}
	git("", "init", "-q", "-b", branch)
	tree := git("", "hash-object", "-w", "-t", "tree", "--stdin")
	const author = "Synthetic <synthetic@example.invalid> 1700000000 +0000"
	id := git("tree "+tree+"\nauthor "+author+"\ncommitter "+author+"\n\n"+subject+"\n", "hash-object", "-w", "-t", "commit", "--stdin")
	git("", "update-ref", "HEAD", id)
	if err := os.WriteFile(filepath.Join(root, name), []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if git("", "branch", "--show-current") != branch || git("", "log", "-1", "--format=%s") != subject || !strings.Contains(git("", "status", "--porcelain"), name) {
		t.Fatal("git did not see the private repository markers")
	}
	t.Log("git confirmed the ancestor branch, commit, and untracked file")
	return []string{branch, subject, id[:7], name}
}
