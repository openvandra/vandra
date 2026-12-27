package app

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	branchQuery = "git.branch"
	// maxGitPointer bounds a .git file or HEAD read; both are one short line.
	maxGitPointer = 4 << 10
)

// branchReader answers which branch a checkout is on from its HEAD, so a
// page listing many projects spawns no git for each.
type branchReader struct{ a *App }

func (h branchReader) Query(ctx context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	var q apppb.ReadBranch
	if err := proto.Unmarshal(args, &q); err != nil {
		return nil, invalid("malformed branch query")
	}
	path := q.GetPath()
	if err := h.a.readableWorktree(ctx, path); err != nil {
		return nil, err
	}
	name, err := checkedOut(ctx, path)
	if err != nil {
		return nil, err
	}
	return proto.Marshal(&apppb.Branch{Name: name})
}

// checkedOut is the branch of the checkout whose own directory is path:
// empty for a directory that is no checkout's own, or a detached HEAD.
func checkedOut(ctx context.Context, path string) (string, error) {
	dir, ok := gitDir(path)
	if !ok {
		return "", nil
	}
	head, ok := readPointer(filepath.Join(dir, "HEAD"))
	if !ok {
		return "", nil
	}
	name, ok := strings.CutPrefix(head, "ref: refs/heads/")
	if !ok {
		return "", nil
	}
	if name == ".invalid" {
		// A reftable repository keeps HEAD in its tables; ask git.
		b, _, err := worktreeGit(ctx, path, "symbolic-ref", "--quiet", "--short", "HEAD")
		if err != nil || ctx.Err() != nil {
			return "", ctx.Err()
		}
		return strings.TrimSpace(string(b)), nil
	}
	return name, nil
}

// gitDir is the git directory of the checkout at path: its .git directory,
// or the one a linked worktree's or submodule's .git file names.
func gitDir(path string) (string, bool) {
	dot := filepath.Join(path, ".git")
	st, err := os.Stat(dot)
	if err != nil {
		return "", false
	}
	if st.IsDir() {
		return dot, true
	}
	line, ok := readPointer(dot)
	if !ok {
		return "", false
	}
	dir, ok := strings.CutPrefix(line, "gitdir: ")
	if !ok || dir == "" {
		return "", false
	}
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(path, dir)
	}
	return dir, true
}

// readPointer reads the first line of a small regular file.
func readPointer(name string) (string, bool) {
	if st, err := os.Stat(name); err != nil || !st.Mode().IsRegular() {
		return "", false
	}
	f, _, err := openRegular(name)
	if err != nil {
		return "", false
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, maxGitPointer+1))
	if err != nil || len(b) > maxGitPointer {
		return "", false
	}
	line, _, _ := strings.Cut(string(b), "\n")
	return strings.TrimSuffix(line, "\r"), true
}
