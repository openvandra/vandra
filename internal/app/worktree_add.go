package app

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const addWorktreeQuery = "worktree.add"

func worktreeIDForCommand(peer keywire.Key, cmdID [16]byte) string {
	h := sha256.New()
	h.Write([]byte("vandra worktree\x00"))
	h.Write(peer[:])
	h.Write(cmdID[:])
	var id uri.ID
	copy(id[:], h.Sum(nil))
	return id.String()
}

func (a *App) worktreeAddHandler(ctx context.Context, call state.UnlockedCall) error {
	ctx = withActor(WithoutTx(ctx), deviceActor(call.Peer))
	b, err := a.addWorktreePayload(ctx, worktreeIDForCommand(call.Peer.Key, call.ID), call.Payload)
	if err != nil {
		return err
	}
	return setUnlockedResult(call, b)
}

type worktreeAdder struct{ a *App }

func (h worktreeAdder) Query(ctx context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	return h.a.addWorktreePayload(ctx, "", args)
}

func (a *App) addWorktreePayload(ctx context.Context, dirID string, args []byte) ([]byte, error) {
	var q apppb.AddWorktree
	if err := proto.Unmarshal(args, &q); err != nil {
		return nil, invalid("malformed worktree.add query")
	}
	if err := worktreeDirectory(q.GetPath()); err != nil {
		return nil, err
	}
	checkout, err := a.addWorktreeFor(ctx, dirID, &q)
	if err != nil {
		return nil, err
	}
	return proto.Marshal(checkout)
}

// autoBranch prefixes the branches the Node names: by when they are made,
// in the Node's time, as month, day, hour and minute, or by the command key.
const autoBranch = "vandra/"

// autoTries bounds the names tried for worktrees made in one minute.
const autoTries = 100

func (a *App) addWorktreeFor(ctx context.Context, dirID string, q *apppb.AddWorktree) (*apppb.Checkout, error) {
	path, name, from := q.GetPath(), q.GetBranch(), q.GetFrom()
	if !branchLike(name) || !branchLike(from) {
		return nil, invalid("worktree must name a new branch")
	}
	ok, err := gitRepository(ctx, path)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, invalid("worktree needs a git repository")
	}
	var dir string
	if dirID != "" && a.Worktrees != "" {
		dir, err = filepath.Abs(filepath.Join(a.Worktrees, dirID))
		if err != nil {
			return nil, err
		}
		if name == "" {
			name = autoBranch + dirID[:8]
		}
		if info, statErr := os.Stat(dir); statErr == nil && info.IsDir() {
			if existing, err := existingWorktreeBranch(ctx, dir); err == nil && existing == name {
				return &apppb.Checkout{Path: dir, Branch: existing}, nil
			}
		}
	}
	if name == "" {
		if name, err = freeBranch(ctx, path, autoBranch+time.Now().Format("0102-1504")); err != nil {
			return nil, err
		}
	}
	if err := branchName(ctx, path, name); err != nil {
		return nil, err
	}
	exists, err := hasBranch(ctx, path, name)
	if err != nil {
		return nil, err
	}
	if exists {
		return nil, invalid("worktree branch already exists")
	}
	start := "HEAD"
	if from != "" {
		if err := branchName(ctx, path, from); err != nil {
			return nil, err
		}
		if ok, err := hasBranch(ctx, path, from); err != nil || !ok {
			return nil, cmp.Or(err, invalid("worktree must start at a branch"))
		}
		start = "refs/heads/" + from
	}
	if a.Worktrees == "" {
		return nil, &state.Rejection{Code: "unavailable", Message: "this Node keeps no worktrees"}
	}
	if err := os.MkdirAll(a.Worktrees, 0o700); err != nil {
		return nil, err
	}
	if dir == "" {
		dir, err = filepath.Abs(filepath.Join(a.Worktrees, uri.NewID().String()))
		if err != nil {
			return nil, err
		}
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		if !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		entries, readErr := os.ReadDir(dir)
		if readErr != nil || len(entries) != 0 {
			return nil, err
		}
	}
	// Worktrees survive failed requests and sessions.
	_, partial, err := worktreeGitWrite(ctx, path, "worktree", "add", "-b", name, "--", dir, start)
	if err != nil {
		return nil, err
	}
	if partial {
		return nil, errors.New("git worktree creation exceeds the output limit")
	}
	return &apppb.Checkout{Path: dir, Branch: name}, nil
}

func existingWorktreeBranch(ctx context.Context, dir string) (string, error) {
	b, partial, err := worktreeGit(ctx, dir, "branch", "--show-current")
	if err != nil || partial {
		return "", cmp.Or(err, errors.New("git branch output exceeds the output limit"))
	}
	return strings.TrimSpace(string(b)), nil
}

// branchLike rules out what git would take for an option, and what no
// branch name can be, before git sees it.
func branchLike(name string) bool {
	return !strings.HasPrefix(name, "-") && !strings.ContainsRune(name, 0) && len(name) <= maxPath
}

// branchName fails as "invalid" for what git takes for no branch's name.
func branchName(ctx context.Context, path, name string) error {
	b, partial, err := worktreeGit(ctx, path, "check-ref-format", "--branch", name)
	var exit *exec.ExitError
	if errors.As(err, &exit) || partial || err == nil && strings.TrimSuffix(string(b), "\n") != name {
		return invalid("worktree must name a new branch")
	}
	return err
}

// hasBranch says whether the repository at path has the branch name.
func hasBranch(ctx context.Context, path, name string) (bool, error) {
	_, _, err := worktreeGit(ctx, path, "show-ref", "--verify", "--quiet", "--", "refs/heads/"+name)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return false, nil
	}
	return err == nil, err
}

// freeBranch is base, or base and the first count after it no branch of
// the repository at path has.
func freeBranch(ctx context.Context, path, base string) (string, error) {
	for n := 1; n <= autoTries; n++ {
		name := base
		if n > 1 {
			name = fmt.Sprintf("%s-%d", base, n)
		}
		if ok, err := hasBranch(ctx, path, name); err != nil || !ok {
			return name, err
		}
	}
	return "", invalid("too many worktrees made this minute")
}
