package selfupdate

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// Codesign checks macOS code signatures.
type Codesign interface {
	// Verify fails unless the app and all the code in it are validly
	// signed with a certificate Apple issued to team.
	Verify(ctx context.Context, app, team string) error
	// Team is the Team ID the app is signed with, "" for none.
	Team(ctx context.Context, app string) (string, error)
}

// codesignTool checks with the system's codesign command.
type codesignTool struct{}

func (codesignTool) Verify(ctx context.Context, app, team string) error {
	// The Team ID alone is only text in a certificate; the requirement also
	// asks that Apple issued it.
	req := fmt.Sprintf("=anchor apple generic and certificate leaf[subject.OU] = %q", team)
	if out, err := updateTool(ctx, "/usr/bin/codesign", "--verify", "--deep", "--strict", "-R", req, app).CombinedOutput(); err != nil {
		return fmt.Errorf("codesign --verify: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (codesignTool) Team(ctx context.Context, app string) (string, error) {
	// codesign describes the signature on standard error.
	out, err := updateTool(ctx, "/usr/bin/codesign", "--display", "--verbose=2", app).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("codesign --display: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return teamOf(string(out))
}

// teamOf reads the Team ID from codesign --display's description.
func teamOf(out string) (string, error) {
	for line := range strings.SplitSeq(out, "\n") {
		if team, ok := strings.CutPrefix(strings.TrimSpace(line), "TeamIdentifier="); ok {
			if team == "not set" {
				return "", nil
			}
			return team, nil
		}
	}
	return "", errors.New("codesign names no team")
}

// The macOS tools use absolute paths. They need no account, agent or
// loader variables from the process that started the Node.
func updateTool(ctx context.Context, path string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=C"}
	return cmd
}
