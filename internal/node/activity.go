package node

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// ErrActivityUnsupported reports that a Node answered on the control socket,
// but is an older build that does not implement the activity request.
var ErrActivityUnsupported = errors.New("node: running Node does not support task status checks")

// ActivityInfo summarizes active work on a running Node without changing state.
// Known is false whenever any source could not be confirmed; callers must treat
// Known == false as uncertain rather than idle.
type ActivityInfo struct {
	Known           bool     `json:"known"`
	Turns           int      `json:"turns,omitempty"`
	Background      int      `json:"background,omitempty"`
	AgentOperations int      `json:"agent_operations,omitempty"`
	Terminals       int      `json:"terminals,omitempty"`
	ExitRuns        int      `json:"exit_runs,omitempty"`
	Updating        bool     `json:"updating,omitempty"`
	UnknownReasons  []string `json:"unknown_reasons,omitempty"`
}

// Busy reports whether any active work was observed.
func (a ActivityInfo) Busy() bool {
	return a.Turns > 0 || a.Background > 0 || a.AgentOperations > 0 || a.Terminals > 0 || a.ExitRuns > 0 || a.Updating
}

// Summary formats observed active work as a short human-readable phrase.
func (a ActivityInfo) Summary() string {
	var parts []string
	if a.Turns > 0 {
		parts = append(parts, pluralCount(a.Turns, "active turn", "active turns"))
	}
	if a.Background > 0 {
		parts = append(parts, pluralCount(a.Background, "session with background tasks", "sessions with background tasks"))
	}
	if a.AgentOperations > 0 {
		parts = append(parts, pluralCount(a.AgentOperations, "agent install/update", "agent installs/updates"))
	}
	if a.Terminals > 0 {
		parts = append(parts, pluralCount(a.Terminals, "open terminal", "open terminals"))
	}
	if a.ExitRuns > 0 {
		parts = append(parts, pluralCount(a.ExitRuns, "hosted Exit run", "hosted Exit runs"))
	}
	if a.Updating {
		parts = append(parts, "a Node update in progress")
	}
	return strings.Join(parts, ", ")
}

func pluralCount(n int, singular, plural string) string {
	if n == 1 {
		return "1 " + singular
	}
	return fmt.Sprintf("%d %s", n, plural)
}

// Activity queries the running Node in dir over the control socket for active
// work without mutating state or creating files.
func Activity(dir string) (ActivityInfo, error) {
	answer, err := Ask(dir, "activity")
	if err != nil {
		if strings.TrimSpace(err.Error()) == "unknown request" {
			return ActivityInfo{}, ErrActivityUnsupported
		}
		return ActivityInfo{}, err
	}
	var info ActivityInfo
	if err := json.Unmarshal([]byte(answer), &info); err != nil {
		return ActivityInfo{}, fmt.Errorf("node: malformed activity response: %w", err)
	}
	return info, nil
}
