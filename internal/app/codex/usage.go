package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"time"

	"github.com/openvandra/vandra/internal/app"
)

// Ledger lists every rollout in Home, archived ones too.
func (a *Agent) Ledger(ctx context.Context) ([]app.LedgerFile, error) {
	var out []app.LedgerFile
	for _, pattern := range []string{
		filepath.Join(a.Home, "sessions", "*", "*", "*", "rollout-*.jsonl"),
		filepath.Join(a.Home, "archived_sessions", "rollout-*.jsonl"),
	} {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		paths, err := filepath.Glob(pattern)
		if err != nil {
			return nil, err
		}
		for _, p := range paths {
			if thread := threadOf(p); thread != "" {
				out = append(out, app.LedgerFile{Path: p, Native: thread, Main: true})
			}
		}
	}
	return out, nil
}

// threadOf returns the thread a rollout's name ends in, a UUID, or "".
func threadOf(path string) string {
	name := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	if len(name) < 36 {
		return ""
	}
	id := name[len(name)-36:]
	for i, c := range id {
		switch {
		case i == 8 || i == 13 || i == 18 || i == 23:
			if c != '-' {
				return ""
			}
		case (c < '0' || c > '9') && (c < 'a' || c > 'f'):
			return ""
		}
	}
	return id
}

// Meter reads the usage in a rollout. Which model a request asked comes
// from its turn's context before it, and its provider from the session's
// start.
func (*Agent) Meter() app.Meter { return &meter{} }

// The token count following a usage record carries the current window.
// It updates the last measurement without billing the request twice.
func (*Agent) CompactionMeter() app.Meter { return &meter{forCompaction: true} }

type meter struct {
	forCompaction        bool
	provider, model, cwd string
	window               int64
	// recorded marks a request recorded on its own since the last token
	// count, which then repeats it.
	recorded bool
}

type meterState struct {
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model,omitempty"`
	Cwd      string `json:"cwd,omitempty"`
	Window   int64  `json:"window,omitempty"`
	Recorded bool   `json:"recorded,omitempty"`
}

func (m *meter) State() []byte {
	b, _ := json.Marshal(meterState{m.provider, m.model, m.cwd, m.window, m.recorded})
	return b
}

func (m *meter) Resume(state []byte) error {
	var s meterState
	if err := json.Unmarshal(state, &s); err != nil {
		return err
	}
	m.provider, m.model, m.cwd, m.window, m.recorded = s.Provider, s.Model, s.Cwd, s.Window, s.Recorded
	return nil
}

type tokenUsage struct {
	Input      int64 `json:"input_tokens"`
	Cached     int64 `json:"cached_input_tokens"`
	CacheWrite int64 `json:"cache_write_input_tokens"`
	Output     int64 `json:"output_tokens"`
}

// tokens maps Codex's counts, whose input includes what the cache gave or
// took, and whose output includes reasoning.
func (u tokenUsage) tokens() app.Tokens {
	return app.Tokens{
		Input:      max(0, u.Input-u.Cached-u.CacheWrite),
		CacheRead:  u.Cached,
		CacheWrite: u.CacheWrite,
		Output:     u.Output,
	}
}

var meterKeys = [][]byte{[]byte(`"session_meta"`), []byte(`"turn_context"`), []byte(`"token_usage_record"`), []byte(`"token_count"`), []byte(`"compacted"`), []byte(`"ContextCompaction"`)}

func (m *meter) Line(b []byte) []app.Usage {
	// Lines of no interest, most of them, are passed by undecoded.
	interesting := false
	for _, k := range meterKeys {
		if bytes.Contains(b, k) {
			interesting = true
			break
		}
	}
	if !interesting {
		return nil
	}
	var l struct {
		Timestamp time.Time       `json:"timestamp"`
		Type      string          `json:"type"`
		Payload   json.RawMessage `json:"payload"`
	}
	if json.Unmarshal(b, &l) != nil {
		return nil
	}
	if l.Type == "compacted" {
		return []app.Usage{{At: l.Timestamp, Compacted: true}}
	}
	var p struct {
		Item struct {
			Type string `json:"type"`
		} `json:"item"`
		Type     string      `json:"type"`
		Provider string      `json:"model_provider"`
		Model    string      `json:"model"`
		Cwd      string      `json:"cwd"`
		Response string      `json:"response_id"`
		Usage    *tokenUsage `json:"usage"`
		Info     *struct {
			Last   *tokenUsage `json:"last_token_usage"`
			Window int64       `json:"model_context_window"`
		} `json:"info"`
	}
	if json.Unmarshal(l.Payload, &p) != nil {
		return nil
	}
	switch {
	case l.Type == "event_msg" && p.Type == "item_completed" && p.Item.Type == "ContextCompaction":
		return []app.Usage{{At: l.Timestamp, Compacted: true}}
	case l.Type == "session_meta":
		m.provider = p.Provider
		if p.Cwd != "" {
			m.cwd = p.Cwd
		}
	case l.Type == "turn_context":
		if m.forCompaction && m.model != p.Model {
			m.window = 0
		}
		m.model = p.Model
		if p.Cwd != "" {
			m.cwd = p.Cwd
		}
	case l.Type == "token_usage_record" && p.Usage != nil:
		m.recorded = true
		return []app.Usage{m.usage(p.Response, l.Timestamp, *p.Usage)}
	case l.Type == "event_msg" && p.Type == "token_count" && p.Info != nil:
		if p.Info.Window > 0 {
			m.window = p.Info.Window
		}
		recorded := m.recorded
		m.recorded = false
		// Older rollouts count tokens only here.
		if (!recorded || m.forCompaction) && p.Info.Last != nil {
			return []app.Usage{m.usage("", l.Timestamp, *p.Info.Last)}
		}
	}
	return nil
}

func (m *meter) usage(id string, at time.Time, u tokenUsage) app.Usage {
	return app.Usage{
		ID: id, At: at, Provider: m.provider, Through: throughOf(m.provider), Model: m.model, Cwd: m.cwd,
		Tokens: u.tokens(), Window: m.window,
	}
}
