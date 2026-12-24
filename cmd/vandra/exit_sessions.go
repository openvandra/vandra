package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// claudeConfigDir is where Claude Code keeps its sign-in and settings.
func claudeConfigDir() (string, error) {
	if dir := os.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		return dir, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".claude"), nil
}

// dedicatedConfig names the variable by which a standalone Exit is told
// that Claude Code's configuration is its own, as in the Exit image. Never
// guessed: a CLAUDE_CONFIG_DIR, a container or a platform may still be
// the person's own.
const dedicatedConfig = "VANDRA_EXIT_DEDICATED_CONFIG"

// dedicateClaudeSessions links Claude Code's session records into ram
// when the configuration is declared the Exit's own. Otherwise they are
// left where they are, the person's, and each run removes only its own
// process's records as it ends.
func dedicateClaudeSessions(ram string) error {
	if os.Getenv(dedicatedConfig) != "1" {
		return nil
	}
	config, err := claudeConfigDir()
	if err != nil {
		return err
	}
	return linkClaudeSessions(config, ram)
}

// linkClaudeSessions points Claude Code's per-process session records,
// sessions/<pid>.json and its key, at the Exit's RAM area, which a
// standalone Exit owns: nothing of a borrowed run's processes stays on
// disk. Earlier records are removed; nothing else of the configuration,
// its sign-in included, is touched. It fails, leaving baseline storage,
// unless the link resolves into ram.
func linkClaudeSessions(config, ram string) error {
	target := filepath.Join(ram, "claude-sessions")
	if err := os.MkdirAll(target, 0o700); err != nil {
		return err
	}
	link := filepath.Join(config, "sessions")
	st, err := os.Lstat(link)
	switch {
	case err == nil && st.Mode()&os.ModeSymlink != 0:
		if err := os.Remove(link); err != nil {
			return err
		}
	case err == nil && st.IsDir():
		entries, err := os.ReadDir(link)
		if err != nil {
			return err
		}
		// All checked before any is removed.
		for _, e := range entries {
			if !e.Type().IsRegular() || !strings.HasSuffix(e.Name(), ".json") && !strings.HasSuffix(e.Name(), ".key") {
				return errors.New("unexpected entry in Claude sessions")
			}
		}
		for _, e := range entries {
			if err := os.Remove(filepath.Join(link, e.Name())); err != nil {
				return err
			}
		}
		if err := os.Remove(link); err != nil {
			return err
		}
	case err == nil:
		return errors.New("the Claude sessions path is not a directory")
	case !os.IsNotExist(err):
		return err
	}
	if err := os.MkdirAll(config, 0o700); err != nil {
		return err
	}
	if err := os.Symlink(target, link); err != nil {
		return err
	}
	real, err := filepath.EvalSymlinks(link)
	if err != nil {
		return err
	}
	ramReal, err := filepath.EvalSymlinks(ram)
	if err != nil || !strings.HasPrefix(real, ramReal+string(filepath.Separator)) {
		return errors.New("the Claude sessions are outside the RAM area")
	}
	return nil
}
