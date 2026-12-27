//go:build linux || darwin

package agyacp

import (
	"errors"
	"os"
	"path/filepath"
)

const (
	oauthTokenFile       = "antigravity-oauth-token"
	unifiedTokenFile     = oauthTokenFile + "-unified"
	oauthTokenBackupFile = oauthTokenFile + ".prev"
	movingTokens         = ".login-moving"
	previousTokens       = ".login-prev"
	discardedTokens      = ".login-discard"
	tokenLink            = ".login-link"
)

var tokenNames = [...]string{unifiedTokenFile, oauthTokenFile}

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

// A refresh may replace either file by rename. Prefer the most recently
// modified nonempty file, with unified first on a tie. Where both names
// already exist, make them refer to the same inode so even an older agy
// reads the renewal. Never copy the contents or invent a second name.
func prepareTokens(dir string) (bool, error) {
	files, err := tokenFiles(dir)
	if err != nil || len(files) == 0 {
		return false, err
	}
	best := files[0]
	if len(files) == 2 && !os.SameFile(best, files[1]) {
		other := files[1]
		if best.Size() == 0 || other.Size() > 0 && other.ModTime().After(best.ModTime()) {
			best, other = other, best
		}
		if best.Size() == 0 {
			return false, nil
		}
		root, err := os.OpenRoot(dir)
		if err != nil {
			return false, err
		}
		defer func() { _ = root.Close() }()
		if err := root.Link(best.Name(), tokenLink); err != nil {
			return false, err
		}
		defer func() { _ = root.Remove(tokenLink) }()
		linked, err := root.Lstat(tokenLink)
		if err != nil {
			return false, err
		}
		current, err := root.Lstat(other.Name())
		if err != nil {
			return false, err
		}
		if !os.SameFile(linked, best) || !os.SameFile(current, other) || !current.ModTime().Equal(other.ModTime()) {
			return false, errors.New("agy-acp: credential changed during refresh")
		}
		if err := root.Rename(tokenLink, other.Name()); err != nil {
			return false, err
		}
	}
	return best.Size() > 0, nil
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
	if err := root.Remove(tokenLink); err != nil && !errors.Is(err, os.ErrNotExist) {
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

// Concurrent probes and cached runtime users must not race each other to
// reconcile a pair, or recover the backup while sign-in is verifying it.
func (a *Agent) prepareAccountTokens(id string, verifying bool) (bool, error) {
	exists, err := verifyRealDirChain(a.dir, "accounts", id, "home", ".gemini", "antigravity-cli")
	if err != nil || !exists {
		return false, err
	}
	dir := filepath.Join(a.dir, "accounts", id, "home", ".gemini", "antigravity-cli")
	if !verifying {
		if err := restoreTokens(dir); err != nil {
			return false, err
		}
	}
	return prepareTokens(dir)
}
