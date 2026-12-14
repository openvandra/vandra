package safegit

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

var pinned = sync.OnceValues(func() (string, error) {
	p, err := find(os.Getenv("PATH"))
	if err != nil {
		return "", err
	}
	return p, supported(p)
})

// Path is the git program the Node runs: the first on PATH that is a
// native executable, not a script such as a wrapper someone put before
// it, with its links resolved, found once and kept, so a later change to
// a directory on PATH cannot substitute it. The Node calls it at start,
// before any agent runs.
func Path() (string, error) { return pinned() }

func find(list string) (string, error) {
	for _, dir := range filepath.SplitList(list) {
		if !filepath.IsAbs(dir) {
			continue // relative entries depend on the working directory
		}
		p, err := filepath.EvalSymlinks(filepath.Join(dir, program))
		if err == nil && native(p) {
			return p, nil
		}
	}
	return "", errors.New("git is not installed")
}

// supported refuses a git older than 2.32, which would ignore the
// overrides given through GIT_CONFIG_COUNT (2.31) or read the user's
// global configuration in spite of GIT_CONFIG_GLOBAL (2.32).
func supported(git string) error {
	cmd := exec.Command(git, "version")
	cmd.Env = base(false)
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("git version: %w", err)
	}
	return recent(string(out))
}

func recent(out string) error {
	major, minor, ok := version(out)
	if !ok {
		return fmt.Errorf("unrecognized git version %q", strings.TrimSpace(out))
	}
	if major < 2 || major == 2 && minor < 32 {
		return fmt.Errorf("git %d.%d is too old; the Node needs git 2.32 or later", major, minor)
	}
	return nil
}

func version(s string) (major, minor int, ok bool) {
	rest, found := strings.CutPrefix(strings.TrimSpace(s), "git version ")
	if !found {
		return 0, 0, false
	}
	fields := strings.Fields(rest)
	if len(fields) == 0 {
		return 0, 0, false
	}
	parts := strings.SplitN(fields[0], ".", 3)
	if len(parts) < 2 {
		return 0, 0, false
	}
	major, err1 := strconv.Atoi(parts[0])
	minor, err2 := strconv.Atoi(parts[1])
	return major, minor, err1 == nil && err2 == nil
}
