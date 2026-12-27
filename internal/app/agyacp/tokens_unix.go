//go:build linux || darwin

package agyacp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"
)

const (
	oauthTokenFile       = "antigravity-oauth-token"
	unifiedTokenFile     = oauthTokenFile + "-unified"
	oauthTokenBackupFile = oauthTokenFile + ".prev"
	movingTokens         = ".login-moving"
	previousTokens       = ".login-prev"
	discardedTokens      = ".login-discard"
)

var tokenNames = [...]string{unifiedTokenFile, oauthTokenFile}

// Plugin generations overlap during an upgrade. Lock the account directory
// itself so no lock file can be moved with a credential or staging HOME.
func tryAccountLock(dir string, mode int) (*os.File, error) {
	f, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), mode|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errAccountBusy
		}
		return nil, err
	}
	// A concurrent deletion can leave a waiter on an unlinked inode.
	held, statErr := f.Stat()
	current, pathErr := os.Lstat(dir)
	if pathErr != nil {
		_ = f.Close()
		return nil, pathErr
	}
	if statErr != nil || !os.SameFile(held, current) {
		_ = f.Close()
		return nil, errAccountBusy
	}
	return f, nil
}

func lockAccountRead(ctx context.Context, dir string) (*os.File, error) {
	limit, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	for limit.Err() == nil {
		lock, err := tryAccountLock(dir, syscall.LOCK_SH)
		if err == nil {
			err = checkAccountRead(lock)
			if err == nil {
				return lock, nil
			}
			_ = lock.Close()
			if !errors.Is(err, errRecoveryNeeded) {
				return nil, err
			}
			// Never wait for a writer while holding a shared lock. If a
			// different reader wins recovery, retry as a reader too.
			lock, err = tryAccountLock(dir, syscall.LOCK_EX)
			if err == nil {
				_, err = recoverLogin(lock)
				_ = lock.Close()
				if err != nil {
					return nil, err
				}
				continue
			}
		}
		if !errors.Is(err, errAccountBusy) {
			return lock, err
		}
		select {
		case <-limit.Done():
		case <-time.After(20 * time.Millisecond):
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return nil, errAccountBusy
}

// The empty unified-session sidecar is not a credential. Check both real
// names even if agy would ignore one of them in this version.
func tokenFiles(dir string) ([]os.FileInfo, error) {
	var files []os.FileInfo
	for _, name := range tokenNames {
		info, err := os.Lstat(filepath.Join(dir, name))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			return nil, errors.New("agy-acp: credential path is not a regular file")
		}
		files = append(files, info)
	}
	return files, nil
}

func hasToken(files []os.FileInfo) bool {
	return slices.ContainsFunc(files, func(file os.FileInfo) bool { return file.Size() > 0 })
}

// Only agy knows which of two existing names to use. An atomic refresh
// can split a hard link, and neither timestamps nor inodes tell us why.
func prepareTokens(dir string) (bool, error) {
	files, err := tokenFiles(dir)
	if err != nil || !hasToken(files) {
		return false, err
	}
	if len(files) == 1 {
		if err := linkToken(dir, files[0].Name()); err != nil {
			return false, err
		}
	}
	return true, nil
}

func linkToken(dir, source string) error {
	missing := unifiedTokenFile
	if source == unifiedTokenFile {
		missing = oauthTokenFile
	}
	err := os.Link(filepath.Join(dir, source), filepath.Join(dir, missing))
	if errors.Is(err, os.ErrExist) {
		// A running agy published its renewal first.
		return nil
	}
	return err
}

// A directory rename publishes the complete backup (even an empty one for
// first sign-in). Until then a crash may have moved only one of two files.
func backupTokens(root *os.Root, files []os.FileInfo) error {
	if err := root.Mkdir(movingTokens, 0o700); err != nil {
		return err
	}
	for _, file := range files {
		name := file.Name()
		if err := root.Chmod(name, 0o600); err != nil {
			return err
		}
		if err := root.Rename(name, filepath.Join(movingTokens, name)); err != nil {
			return err
		}
	}
	return root.Rename(movingTokens, previousTokens)
}

func checkBackup(root *os.Root, files []os.FileInfo) error {
	for _, file := range files {
		info, err := root.Lstat(filepath.Join(previousTokens, file.Name()))
		if err != nil {
			return err
		}
		if !os.SameFile(info, file) {
			return errors.New("agy-acp: previous login changed")
		}
	}
	return nil
}

// Switch back to the partial state before restoring any names, so recovery
// itself can be interrupted and resumed without deleting a restored token.
func restoreTokens(dir string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	if err := root.RemoveAll(discardedTokens); err != nil {
		return err
	}
	complete, err := verifyRealDirChain(dir, previousTokens)
	if err != nil {
		return err
	}
	partial, err := verifyRealDirChain(dir, movingTokens)
	if err != nil {
		return err
	}
	if !complete && !partial {
		// Older plugins only ever replaced the legacy name.
		fi, err := root.Lstat(oauthTokenBackupFile)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if !fi.Mode().IsRegular() {
			return errors.New("agy-acp: invalid credential backup")
		}
		if _, err := tokenFiles(dir); err != nil {
			return err
		}
		if err := root.Chmod(oauthTokenBackupFile, 0o600); err != nil {
			return err
		}
		return root.Rename(oauthTokenBackupFile, oauthTokenFile)
	}
	backup := movingTokens
	if complete {
		if partial {
			return errors.New("agy-acp: conflicting credential backups")
		}
		backup = previousTokens
	}
	files, err := tokenFiles(filepath.Join(dir, backup))
	if err != nil {
		return err
	}
	live, err := tokenFiles(dir)
	if err != nil {
		return err
	}
	if complete {
		for _, file := range live {
			if err := root.Remove(file.Name()); err != nil {
				return err
			}
		}
		if err := root.Rename(previousTokens, movingTokens); err != nil {
			return err
		}
	}
	for _, file := range files {
		if err := root.Rename(filepath.Join(movingTokens, file.Name()), file.Name()); err != nil {
			return err
		}
	}
	return root.Remove(movingTokens)
}
