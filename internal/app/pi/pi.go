// Package pi drives pi coding agent sessions through pi's RPC mode, one
// process a turn, and projects their transcripts from pi's own session
// files.
package pi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/internal/hidden"
	"github.com/openvandra/vandra/internal/apppb"
)

// minVersion is the oldest pi whose RPC mode, session files and
// extension events the adapter was tested with.
var minVersion = [3]int{1, 6, 0}

type Agent struct {
	// Command is the pi executable.
	Command string
	// Holds stores session holder sockets; Holder runs the holder command.
	// With no Holder, holders live within this process.
	Holds     string
	Holder    []string
	holdsOnce sync.Once
	holdsDir  string
	holdsErr  error
	// Home is pi's agent directory, where its settings and models live.
	Home string
	// Sessions is where pi keeps session files, a folder per directory.
	Sessions string
	// Extension is the file of Vandra's extension, which every process
	// loads: it holds tool calls to the session's level and offers the
	// turn's tools.
	Extension string

	mu          sync.Mutex
	discovering *discovery
	// extensions is an immutable snapshot from the most recent picker probe.
	extensions      []availableModel
	extensionsUntil time.Time
	// paths caches session files by native id.
	paths map[string]string
	// live are the turns running, by session id, to steer.
	live map[string]*process
	// windows caches each model's context window, provider/id to tokens,
	// as pi reports it at a turn or in its model list: the share of a
	// context a session fills, for models the prices do not cover.
	windows map[string]int64
}

// learnWindow records a model's context window, as pi reports it.
func (a *Agent) learnWindow(provider, id string, window int64) {
	if provider == "" || id == "" || window <= 0 {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.windows == nil {
		a.windows = map[string]int64{}
	}
	a.windows[provider+"/"+id] = window
}

// windowOf is the context window pi reported for a model, or 0 if none.
func (a *Agent) windowOf(provider, id string) int64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.windows[provider+"/"+id]
}

// New runs pi as command, or as found on PATH if command is empty, with
// its agent directory ($PI_CODING_AGENT_DIR or ~/.pi/agent), and writes
// Vandra's extension under dir.
func New(dir, command string) (*Agent, error) {
	cmd, err := command, error(nil)
	if cmd == "" {
		if cmd, err = exec.LookPath("pi"); err != nil {
			return nil, err
		}
	}
	home := os.Getenv("PI_CODING_AGENT_DIR")
	if home == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		home = filepath.Join(h, ".pi", "agent")
	}
	ext, err := writeExtension(dir)
	if err != nil {
		return nil, err
	}
	return &Agent{Command: cmd, Home: home, Sessions: sessionsDir(home), Extension: ext}, nil
}

// sessionsDir is where pi keeps sessions: as its environment says, else
// its settings, else under its agent directory.
func sessionsDir(home string) string {
	if d := os.Getenv("PI_CODING_AGENT_SESSION_DIR"); d != "" {
		return d
	}
	var settings struct {
		SessionDir string `json:"sessionDir"`
	}
	if b, err := os.ReadFile(filepath.Join(home, "settings.json")); err == nil &&
		json.Unmarshal(b, &settings) == nil && filepath.IsAbs(settings.SessionDir) {
		return settings.SessionDir
	}
	return filepath.Join(home, "sessions")
}

// CheckVersion fails for a pi older than the adapter knows.
func (a *Agent) CheckVersion(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := hidden.CommandContext(ctx, a.Command, "--version").Output()
	if err != nil {
		return fmt.Errorf("pi: %w", err)
	}
	v, ok := parseVersion(string(out))
	if !ok {
		return fmt.Errorf("pi: unknown version %q", strings.TrimSpace(string(out)))
	}
	for i := range v {
		if v[i] != minVersion[i] {
			if v[i] < minVersion[i] {
				return fmt.Errorf("pi %d.%d.%d is too old: Vandra needs %d.%d.%d or later", v[0], v[1], v[2], minVersion[0], minVersion[1], minVersion[2])
			}
			break
		}
	}
	return nil
}

func parseVersion(s string) ([3]int, bool) {
	var v [3]int
	f := strings.Fields(s)
	if len(f) == 0 {
		return v, false
	}
	parts := strings.SplitN(strings.TrimPrefix(f[len(f)-1], "v"), ".", 3)
	if len(parts) != 3 {
		return v, false
	}
	for i, p := range parts {
		p, _, _ = strings.Cut(p, "-")
		n, err := strconv.Atoi(p)
		if err != nil {
			return v, false
		}
		v[i] = n
	}
	return v, true
}

// Resume is pi's own way to go on with a session.
func (*Agent) Resume() string { return "pi --session {id}" }

func (*Agent) Forks() {}

func (*Agent) PrepareRewind(app.SessionRef) error { return nil }

const (
	levelAsk      = "ask"
	levelAutoEdit = "auto-edit"
	levelReadOnly = "read-only"
	levelFull     = "full"
)

// Permissions are held by Vandra's extension, as pi itself asks for none.
func (*Agent) Permissions() []*apppb.PermissionLevel {
	return []*apppb.PermissionLevel{
		{Id: levelReadOnly, Label: "Read only", Description: "Reads and searches; runs and changes nothing", Risk: apppb.PermissionRisk_PERMISSION_RISK_READ_ONLY},
		{Id: levelAsk, Label: "Ask", Description: "Asks before running commands or changing files", Risk: apppb.PermissionRisk_PERMISSION_RISK_ASK, Default: true},
		{Id: levelAutoEdit, Label: "Auto-edit", Description: "Changes files in the project without asking; asks before running commands", Risk: apppb.PermissionRisk_PERMISSION_RISK_AUTO_EDIT},
		{Id: levelFull, Label: "Full access", Description: "Runs commands and changes files without asking", Risk: apppb.PermissionRisk_PERMISSION_RISK_FULL},
	}
}

func level(s app.SessionRef) string {
	if s.Permission == "" {
		return levelAsk
	}
	return s.Permission
}

// ErrNoModel is a turn's failure when pi has no model to use: it needs a
// provider signed in or given an API key.
var ErrNoModel = errors.New("pi has no model to use: sign in to a provider or set an API key in pi first")
