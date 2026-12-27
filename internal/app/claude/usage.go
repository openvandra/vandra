package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
)

// Ledger lists every session's transcript in Projects and the transcripts
// of its subagents, in <session>/subagents.
func (a *Agent) Ledger(ctx context.Context) ([]app.LedgerFile, error) {
	dirs, err := os.ReadDir(a.Projects)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []app.LedgerFile
	engine := a.engineProjects()
	for _, d := range dirs {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// What the engine answered is counted by those it answered.
		if !d.IsDir() || engine[d.Name()] {
			continue
		}
		project := filepath.Join(a.Projects, d.Name())
		mains, _ := filepath.Glob(filepath.Join(project, "*.jsonl"))
		for _, p := range mains {
			if native := strings.TrimSuffix(filepath.Base(p), ".jsonl"); isUUID(native) {
				out = append(out, app.LedgerFile{Path: p, Native: native, Main: true})
			}
		}
		sessions, _ := filepath.Glob(filepath.Join(project, "*", "subagents"))
		for _, dir := range sessions {
			if native := filepath.Base(filepath.Dir(dir)); isUUID(native) {
				out = append(out, subagents(dir, native)...)
			}
		}
	}
	return out, nil
}

// maxSubagentDepth bounds how deep subagents' transcripts are looked for,
// as those of a workflow's agents are, in workflows/<run>.
const maxSubagentDepth = 3

// subagents lists the subagents' transcripts under dir, agent-*.jsonl.
func subagents(dir, native string) []app.LedgerFile {
	var out []app.LedgerFile
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		if d.IsDir() && strings.Count(rel, string(filepath.Separator)) >= maxSubagentDepth {
			return filepath.SkipDir
		}
		name := d.Name()
		if d.Type().IsRegular() && strings.HasPrefix(name, "agent-") && strings.HasSuffix(name, ".jsonl") {
			out = append(out, app.LedgerFile{Path: p, Native: native})
		}
		return nil
	})
	return out
}

// Meter reads the usage Claude Code records on the agent's messages.
func (*Agent) Meter() app.Meter { return meter{} }

// MetersLinewise says each entry is metered on its own: every one names
// its own model.
func (*Agent) MetersLinewise() {}

type meter struct{}

// Every entry names its own model: there is nothing to carry over.
func (meter) State() []byte         { return nil }
func (meter) Resume(_ []byte) error { return nil }

// usageEntry is what a transcript entry says of the request that made it.
// Each block of a message is an entry of its own, all with the message's
// usage.
type usageEntry struct {
	Compact struct {
		Trigger string `json:"trigger"`
		Before  *int64 `json:"preTokens"`
		After   *int64 `json:"postTokens"`
	} `json:"compactMetadata"`
	Subtype   string    `json:"subtype"`
	Summary   bool      `json:"isCompactSummary"`
	Type      string    `json:"type"`
	Timestamp time.Time `json:"timestamp"`
	Cwd       string    `json:"cwd"`
	Sidechain bool      `json:"isSidechain"`
	RequestID string    `json:"requestId"`
	Message   struct {
		ID    string `json:"id"`
		Model string `json:"model"`
		Usage *struct {
			Input         int64 `json:"input_tokens"`
			CacheWrite    int64 `json:"cache_creation_input_tokens"`
			CacheRead     int64 `json:"cache_read_input_tokens"`
			Output        int64 `json:"output_tokens"`
			CacheCreation *struct {
				Minutes int64 `json:"ephemeral_5m_input_tokens"`
				Hour    int64 `json:"ephemeral_1h_input_tokens"`
			} `json:"cache_creation"`
			Speed string `json:"speed"`
		} `json:"usage"`
	} `json:"message"`
}

var (
	usageKey     = []byte(`"usage"`)
	assistantKey = []byte(`"assistant"`)
)

func (meter) Line(b []byte) []app.Usage {
	// Most entries carry no usage, and some are large; they are passed by
	// without being decoded.
	if (!bytes.Contains(b, usageKey) || !bytes.Contains(b, assistantKey)) &&
		!bytes.Contains(b, []byte(`"compact_boundary"`)) && !bytes.Contains(b, []byte(`"isCompactSummary"`)) {
		return nil
	}
	var e usageEntry
	if json.Unmarshal(b, &e) != nil {
		return nil
	}
	if !e.Sidechain && (e.Type == "system" && e.Subtype == "compact_boundary" || e.Type == "user" && e.Summary) {
		u := app.Usage{At: e.Timestamp, Compacted: true}
		if e.Type == "system" {
			b := &apppb.CompactBoundary{}
			if e.Compact.Trigger == "auto" || e.Compact.Trigger == "manual" {
				b.Trigger = e.Compact.Trigger
			}
			if n := e.Compact.Before; n != nil && *n >= 0 {
				b.BeforeTokens = n
			}
			if n := e.Compact.After; n != nil && *n >= 0 {
				b.AfterTokens = n
			}
			u.Boundary = b
		}
		return []app.Usage{u}
	}
	if e.Type != "assistant" || e.Message.Usage == nil || e.Message.Model == synthetic {
		return nil
	}
	u := e.Message.Usage
	// A record without the split is from before writes could be kept for
	// an hour; one whose split does not add up says no lifetime.
	t := app.Tokens{Input: u.Input, CacheRead: u.CacheRead, CacheWrite: u.CacheWrite, Output: u.Output}
	if c := u.CacheCreation; c != nil && c.Minutes+c.Hour == u.CacheWrite {
		t.CacheWrite, t.CacheWriteHour = c.Minutes, c.Hour
	} else if c != nil {
		t.CacheWrite, t.CacheWriteUnstated = 0, u.CacheWrite
	}
	id := e.Message.ID
	if id == "" {
		id = e.RequestID
	}
	return []app.Usage{{
		ID:       id,
		At:       e.Timestamp,
		Provider: "anthropic",
		Model:    e.Message.Model,
		Cwd:      e.Cwd,
		Tokens:   t,
		Unpriced: u.Speed != "" && u.Speed != "standard",
		Subagent: e.Sidechain,
	}}
}
