package acpagent

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/acp"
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
func (a *Agent) Meter() app.Meter { return meter{resolve: a.ResolveModel} }

// MetersLinewise marks that a stop line says all it used on its own.
func (a *Agent) MetersLinewise() {}

type meter struct {
	resolve func(raw string) (provider, model string)
}

func (meter) State() []byte { return nil }

func (meter) Resume([]byte) error { return nil }

// billableOutput returns the turn's billable output tokens including
// thoughtTokens when the ACP server reports them separately from outputTokens.
func billableOutput(u *acp.PromptUsage) int64 {
	if u.ThoughtTokens <= 0 {
		return u.OutputTokens
	}
	if u.TotalTokens > 0 {
		plain := u.InputTokens + u.OutputTokens
		withCache := plain + u.CachedReadTokens + u.CachedWriteTokens
		if plain == u.TotalTokens || withCache == u.TotalTokens {
			return u.OutputTokens
		}
	}
	return u.OutputTokens + u.ThoughtTokens
}

// Line reads a turn's usage. ACP sums the turn's requests, so their
// prompts are no measure of the context: that is what the agent last
// said it held, unknown where it did not say.
func (m meter) Line(b []byte) []app.Usage {
	var l line
	if json.Unmarshal(b, &l) != nil || l.Kind != lineStop || l.Stop == nil || l.Stop.Usage == nil {
		return nil
	}
	u := l.Stop.Usage
	held := l.Used
	if held == 0 {
		held = -1
	}
	provider, model := "", l.Model
	if m.resolve != nil && l.Model != "" {
		var resolved string
		provider, resolved = m.resolve(l.Model)
		model = cmp.Or(resolved, l.Model)
	}
	return []app.Usage{{
		ID:       "acp:" + l.ID,
		At:       time.UnixMilli(l.At),
		Provider: provider,
		Through:  l.Account,
		Model:    model,
		Cwd:      l.Cwd,
		Tokens: app.Tokens{
			Input:      u.InputTokens,
			CacheRead:  u.CachedReadTokens,
			CacheWrite: u.CachedWriteTokens,
			Output:     billableOutput(u),
		},
		Window:  l.Window,
		Context: held,
	}}
}
