package acpagent

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Bowl42/vandra/internal/app"
)

// Ledger lists the transcripts kept here: ACP keeps no record a Node
// could read, so a session counts from its turns through Vandra.
func (a *Agent) Ledger(ctx context.Context) ([]app.LedgerFile, error) {
	dir := filepath.Join(a.cfg.transcriptRoot(), transcriptsDir)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, err
	}
	var files []app.LedgerFile
	for _, e := range entries {
		native, ok := strings.CutSuffix(e.Name(), ".jsonl")
		if !ok || !e.Type().IsRegular() {
			continue
		}
		files = append(files, app.LedgerFile{Path: filepath.Join(dir, e.Name()), Native: native, Main: true})
	}
	return files, ctx.Err()
}

// Meter reads what each turn used from its stop line.
func (a *Agent) Meter() app.Meter { return meter{} }

// MetersLinewise marks that a stop line says all it used on its own.
func (a *Agent) MetersLinewise() {}

type meter struct{}

func (meter) State() []byte { return nil }

func (meter) Resume([]byte) error { return nil }

// Line reads a turn's usage. ACP sums the turn's requests, so their
// prompts are no measure of the context: that is what the agent last
// said it held, unknown where it did not say.
func (meter) Line(b []byte) []app.Usage {
	var l line
	if json.Unmarshal(b, &l) != nil || l.Kind != lineStop || l.Stop == nil || l.Stop.Usage == nil {
		return nil
	}
	u := l.Stop.Usage
	held := l.Used
	if held == 0 {
		held = -1
	}
	return []app.Usage{{
		ID:    "acp:" + l.ID,
		At:    time.UnixMilli(l.At),
		Model: l.Model,
		Cwd:   l.Cwd,
		Tokens: app.Tokens{
			Input: u.InputTokens, CacheRead: u.CachedReadTokens, CacheWrite: u.CachedWriteTokens, Output: u.OutputTokens,
		},
		Window:  l.Window,
		Context: held,
	}}
}
