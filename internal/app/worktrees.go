package app

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	worktreesQuery = "worktree.list"
	maxCheckouts   = 500
	maxBranches    = 500
)

type worktreeLister struct{ a *App }

func (h worktreeLister) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	var q apppb.ListWorktrees
	if err := proto.Unmarshal(args, &q); err != nil {
		return nil, invalid("malformed worktrees query")
	}
	path := q.GetPath()
	if err := h.a.readableWorktree(ctx, path); err != nil {
		return nil, err
	}
	ok, err := gitRepository(ctx, path)
	if err != nil {
		return nil, err
	}
	if !ok {
		return proto.Marshal(&apppb.Worktrees{})
	}
	// NUL delimiters keep paths containing newlines or quotes intact.
	b, partial, err := worktreeGit(ctx, path, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return nil, err
	}
	out := parseWorktrees(b)
	out.Partial = out.GetPartial() || partial
	for _, checkout := range out.Checkouts {
		checkout.Path = checkoutSpelling(path, checkout.GetPath())
	}
	if t, ok := tokenFrom(ctx, peer); ok {
		switch t.GetScope().GetKind().(type) {
		case *apppb.TokenScope_Project, *apppb.TokenScope_Session:
			out.Checkouts = slices.DeleteFunc(out.Checkouts, func(checkout *apppb.Checkout) bool {
				return h.a.authorizePath(ctx, t.GetScope(), checkout.GetPath(), true) != nil
			})
		}
	}
	// A held branch is marked +, a free one -; branch names hold no newline.
	b, partial, err = worktreeGit(ctx, path, "for-each-ref", "--sort=-committerdate",
		"--format=%(if)%(worktreepath)%(then)+%(else)-%(end)%(refname:lstrip=2)", "refs/heads/")
	if err != nil {
		return nil, err
	}
	out.Partial = out.GetPartial() || partial
	has := map[string]bool{}
	for line := range strings.Lines(string(b)) {
		line = strings.TrimSuffix(line, "\n")
		if line == "" {
			continue
		}
		name := line[1:]
		has[name] = true
		switch {
		case line[0] == '+':
		case len(out.Branches) == maxBranches:
			out.Partial = true
		default:
			out.Branches = append(out.Branches, name)
		}
	}
	out.Main = mainBranch(ctx, path, has)
	return proto.Marshal(out)
}

// mainBranch is the branch new work in the repository at path starts at,
// among those it has.
func mainBranch(ctx context.Context, path string, has map[string]bool) string {
	b, _, err := worktreeGit(ctx, path, "symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD")
	if origin, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "origin/"); err == nil && ok && has[origin] {
		return origin
	}
	for _, name := range []string{"main", "master"} {
		if has[name] {
			return name
		}
	}
	return ""
}

func parseWorktrees(b []byte) *apppb.Worktrees {
	out := &apppb.Worktrees{}
	for len(b) > 0 {
		record, rest, ok := bytes.Cut(b, []byte{0, 0})
		if !ok {
			out.Partial = true
			break
		}
		if len(out.Checkouts) == maxCheckouts {
			out.Partial = true
			break
		}
		c := &apppb.Checkout{}
		for field := range strings.SplitSeq(string(record), "\x00") {
			switch {
			case strings.HasPrefix(field, "worktree "):
				c.Path = filepath.Clean(strings.TrimPrefix(field, "worktree "))
			case strings.HasPrefix(field, "branch refs/heads/"):
				c.Branch = strings.TrimPrefix(field, "branch refs/heads/")
			case field == "prunable" || strings.HasPrefix(field, "prunable "):
				c.Gone = true
			}
		}
		if st, err := os.Stat(c.GetPath()); err != nil || !st.IsDir() {
			c.Gone = true
		}
		out.Checkouts = append(out.Checkouts, c)
		b = rest
	}
	return out
}
