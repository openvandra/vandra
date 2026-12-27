//go:build linux || darwin

package agyacp

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/openvandra/vandra/internal/apppb"
)

func loginReady(dir string) bool {
	if ok, err := verifyRealDirChain(dir, "home", ".gemini", "antigravity-cli"); err != nil || !ok {
		return false
	}
	ok, err := prepareTokens(filepath.Join(dir, "home", ".gemini", "antigravity-cli"))
	return err == nil && ok
}

func (a *Agent) installLogin(ctx context.Context, id string, lock *os.File, staging, email string) (*apppb.PluginAccountProbeResult, string) {
	a.dropRuntime(ctx, id)
	dir := lock.Name()
	target, err := ensureDirChain(dir, "home", ".gemini", "antigravity-cli")
	if err != nil {
		return nil, errSignInFailed
	}
	old, err := tokenFiles(target)
	if err != nil {
		return nil, errSignInFailed
	}

	// Status and discovery can both refresh a token after login. Move
	// what agy actually left in staging, preserving its choice of names.
	settings := filepath.Join("home", ".gemini", "antigravity-cli")
	from := filepath.Join(staging, settings)
	if ok, err := verifyRealDirChain(dir, staging, "home", ".gemini", "antigravity-cli"); err != nil || !ok {
		return nil, errSignInFailed
	}
	next, err := tokenFiles(filepath.Join(dir, from))
	if err != nil || !hasToken(next) {
		return nil, errSignInNoCredFile
	}

	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, errSignInFailed
	}
	defer func() { _ = root.Close() }()
	live, err := root.OpenRoot(settings)
	if err != nil {
		return nil, errSignInFailed
	}
	defer func() { _ = live.Close() }()
	if err := backupTokens(live, old); err != nil {
		if restoreTokens(target) != nil {
			return nil, errSignInRollbackFailed
		}
		return nil, errSignInFailed
	}
	rollback := func() (*apppb.PluginAccountProbeResult, string) {
		a.dropRuntime(ctx, id)
		if checkBackup(live, old) != nil {
			// If the backup was moved back externally, recovery must
			// not interpret the empty directory as a first sign-in.
			_ = live.Remove(previousTokens)
			return nil, errSignInRollbackFailed
		}
		if restoreTokens(target) != nil {
			return nil, errSignInRollbackFailed
		}
		return nil, signInProblem(ctx, nil).GetProblem()
	}
	for _, file := range next {
		src := filepath.Join(from, file.Name())
		if root.Chmod(src, 0o600) != nil || root.Rename(src, filepath.Join(settings, file.Name())) != nil {
			return rollback()
		}
	}
	if hook := a.onAfterTokenSwap; hook != nil && hook(ctx, id) != nil {
		return rollback()
	}
	if ctx.Err() != nil || !loginReady(dir) {
		return rollback()
	}
	result, err := a.probeLocked(ctx, id, lock, false)
	if err != nil || result.GetSignedOut() || !strings.EqualFold(email, result.GetAccount().GetEmail()) || ctx.Err() != nil {
		return rollback()
	}

	// Commit both names together. A crash during cleanup must never
	// restore just one of the previous credentials.
	if checkBackup(live, old) != nil || live.Rename(previousTokens, discardedTokens) != nil {
		return rollback()
	}
	_ = live.RemoveAll(discardedTokens)
	return result, ""
}
