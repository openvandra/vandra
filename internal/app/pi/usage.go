package pi

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/openvandra/vandra/internal/app"
)

// Ledger lists every session file of pi's.
func (a *Agent) Ledger(ctx context.Context) ([]app.LedgerFile, error) {
	var files []app.LedgerFile
	for _, f := range a.files() {
		name := strings.TrimSuffix(filepath.Base(f.path), ".jsonl")
		if _, native, _ := strings.Cut(name, "_"); validID(native) {
			files = append(files, app.LedgerFile{Path: f.path, Native: native, Main: true})
		}
	}
	return files, ctx.Err()
}

// Meter reads what the replies in a session file used.
func (a *Agent) Meter() app.Meter { return &meter{a: a} }

type meter struct {
	// a names each model's context window, learnt at its turns.
	a *Agent
	// Cwd is the session's folder, from its header.
	Cwd string `json:"cwd"`
}

func (m *meter) State() []byte {
	b, _ := json.Marshal(m)
	return b
}

func (m *meter) Resume(state []byte) error { return json.Unmarshal(state, m) }

// Line reads a reply's usage. A fork's copy of its original's replies
// names each as the original does, so it counts once.
func (m *meter) Line(line []byte) []app.Usage {
	var e entry
	if json.Unmarshal(line, &e) != nil {
		return nil
	}
	if e.Type == "session" {
		m.Cwd = e.Cwd
		return nil
	}
	if e.Type == "compaction" {
		at, err := time.Parse(time.RFC3339Nano, e.Timestamp)
		if err != nil {
			return nil
		}
		return []app.Usage{{At: at, Compacted: true}}
	}
	msg := e.Message
	if e.Type != "message" || msg == nil || msg.Role != "assistant" || msg.Usage == nil {
		return nil
	}
	u := msg.Usage
	hour := min(u.CacheWriteHour, u.CacheWrite)
	var window int64
	if m.a != nil {
		window = m.a.windowOf(msg.Provider, msg.Model)
	}
	return []app.Usage{{
		ID:       requestID(*msg),
		At:       time.UnixMilli(msg.Timestamp),
		Provider: msg.Provider,
		Through:  throughOf(msg.Provider),
		Model:    msg.Model,
		Cwd:      m.Cwd,
		Tokens:   app.Tokens{Input: u.Input, CacheRead: u.CacheRead, CacheWrite: u.CacheWrite - hour, CacheWriteHour: hour, Output: u.Output},
		Window:   window,
	}}
}

// throughOf is the id of the Vandra provider a turn given provider went
// through; empty for one of pi's own.
func throughOf(provider string) string {
	id, _ := strings.CutPrefix(provider, providerPrefix)
	if id == provider {
		return ""
	}
	return id
}

// requestID names the request a reply answered, as its usage item does.
func requestID(m message) string {
	return "pi:" + m.Provider + ":" + strconv.FormatInt(m.Timestamp, 10)
}
