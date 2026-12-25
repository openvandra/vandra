package claude

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/openvandra/vandra/internal/app"
)

const (
	// maxRunning bounds the processes listed in Claude Code's own list.
	maxRunning = 256
	// maxRunningEntry bounds one entry of it.
	maxRunningEntry = 64 << 10
	// takeOverWait is how long a process taken over has to end before it
	// is killed.
	takeOverWait = 5 * time.Second
)

// running is an entry of Claude Code's own list of its processes, one file
// per process. Only the fields read here are named: the list keeps other
// files beside them, which are never read.
type running struct {
	PID        int    `json:"pid"`
	SessionID  string `json:"sessionId"`
	Status     string `json:"status"`
	Entrypoint string `json:"entrypoint"`
	ProcStart  string `json:"procStart"`
}

// procStartLayout is how Claude Code writes when its process started, in
// UTC.
const procStartLayout = "Mon Jan _2 15:04:05 2006"

// outside is a process in the list that is still the one listed.
type outside struct {
	running
	// verified is set where its start time matched the listed one, so its
	// pid is not one reused since; start is then that time.
	verified bool
	start    time.Time
	// held is set where a Vandra Node holds it.
	held bool
}

// Elsewhere lists the sessions Claude Code processes outside Vandra run.
func (a *Agent) Elsewhere(ctx context.Context) ([]app.Outside, error) {
	found, err := a.outside()
	if err != nil {
		return nil, err
	}
	out := make([]app.Outside, 0, len(found))
	for _, r := range found {
		if !r.held {
			out = append(out, app.Outside{Native: r.SessionID, Busy: r.Status == "busy", Terminal: r.Entrypoint == "cli"})
		}
	}
	return out, nil
}

// Live lists the sessions a Claude Code process runs, held by a Vandra
// Node or not, and since when. Its background tasks end with it.
func (a *Agent) Live(ctx context.Context) (map[string]time.Time, error) {
	found, err := a.outside()
	if err != nil {
		return nil, err
	}
	out := make(map[string]time.Time, len(found))
	for _, r := range found {
		if since, ok := out[r.SessionID]; !ok || r.start.After(since) {
			out[r.SessionID] = r.start
		}
	}
	return out, nil
}

// TakeOver ends the process outside Vandra running session native: asked to
// end, as on a terminal's hangup, then killed if it has not after a while.
func (a *Agent) TakeOver(ctx context.Context, native string) error {
	found, err := a.outside()
	if err != nil {
		return err
	}
	for _, r := range found {
		if r.SessionID != native || r.held {
			continue
		}
		if !r.verified {
			return errors.New("claude: the process running the session cannot be told apart from another")
		}
		start, _ := time.Parse(procStartLayout, r.ProcStart)
		if err := endProcess(ctx, r.PID, start); err != nil {
			return err
		}
	}
	return nil
}

// proc is what this package knows of a running process.
type proc struct {
	start time.Time
	// name and parent are its command's short name and its parent's.
	name, parent string
}

// ownName is this process's short name, which the Claude Code processes a
// Vandra Node holds have as their parent's: the Node's or its holder's.
var ownName = sync.OnceValue(func() string {
	p, _ := processInfo(os.Getpid())
	return p.name
})

// outside reads Claude Code's list of its processes and keeps those that
// still run as listed.
func (a *Agent) outside() ([]outside, error) {
	if a.Sessions == "" {
		return nil, nil
	}
	entries, err := os.ReadDir(a.Sessions)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	engines := make(map[string]bool, len(a.engineSessions))
	for id := range a.engineSessions {
		engines[id] = true
	}
	a.mu.Unlock()
	var found []outside
	for i, e := range entries {
		if i == maxRunning {
			break
		}
		// Only the process entries: the list keeps other files beside them.
		if !e.Type().IsRegular() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		r, ok := readRunning(filepath.Join(a.Sessions, e.Name()))
		if !ok || !sessionID.MatchString(r.SessionID) || r.PID <= 0 || engines[r.SessionID] {
			continue
		}
		p, ok := processInfo(r.PID)
		if !ok || p.parent == "" {
			continue
		}
		o := outside{running: r, held: p.parent == ownName()}
		if start, err := time.Parse(procStartLayout, r.ProcStart); err == nil {
			// The listed start is to the second.
			if d := p.start.Sub(start); d < -time.Second || d > time.Second {
				continue
			}
			o.verified, o.start = true, start
		}
		found = append(found, o)
	}
	return found, nil
}

func readRunning(path string) (running, bool) {
	var r running
	f, err := os.Open(path)
	if err != nil {
		return r, false
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, maxRunningEntry+1))
	if err != nil || len(b) > maxRunningEntry {
		return r, false
	}
	return r, json.Unmarshal(b, &r) == nil
}
