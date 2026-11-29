package app

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestWorktreeGitBoundsOutput(t *testing.T) {
	main := worktreeRepo(t)
	config := filepath.Join(t.TempDir(), "config")
	write(t, config, "[test]\nlarge = "+strings.Repeat("x", maxGitOutput+100)+"\n")
	b, partial, err := worktreeGit(t.Context(), main, "config", "--file", config, "--get", "test.large")
	if err != nil || !partial || len(b) != maxGitOutput {
		t.Fatalf("read %d bytes, partial %v, error %v", len(b), partial, err)
	}
}

func TestParseWorktreesKeepsOnlyCompleteRecords(t *testing.T) {
	path := t.TempDir()
	first := "worktree " + path + "\x00branch refs/heads/main\x00\x00"
	second := "worktree " + path + "\x00HEAD abc\x00detached\x00\x00"
	for cut := 1; cut < len(second); cut++ {
		out := parseWorktrees([]byte(first + second[:cut]))
		if !out.GetPartial() || len(out.GetCheckouts()) != 1 || out.GetCheckouts()[0].GetBranch() != "main" {
			t.Fatalf("cut at %d: %v", cut, out)
		}
	}
}

func TestParseWorktreesPreservesPathCharacters(t *testing.T) {
	path := filepath.Join(t.TempDir(), "quoted\"tab\tline\n")
	b := []byte("worktree " + path + "\x00branch refs/heads/feature\x00prunable reason\x00\x00")
	out := parseWorktrees(b)
	want := &apppb.Worktrees{Checkouts: []*apppb.Checkout{{Path: path, Branch: "feature", Gone: true}}}
	if !proto.Equal(out, want) {
		t.Fatalf("listing = %v, want %v", out, want)
	}
}
