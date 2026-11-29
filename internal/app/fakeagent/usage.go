package fakeagent

import (
	"cmp"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"time"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

// Model is the model the fake agent pretends to ask by default, one the
// prices know.
const Model = "claude-sonnet-5-5"

// usage is what a reply pretends its model used.
type usage struct {
	At     time.Time `json:"at"`
	Cwd    string    `json:"cwd,omitempty"`
	Model  string    `json:"model,omitempty"`
	Input  int64     `json:"input"`
	Cached int64     `json:"cached"`
	Output int64     `json:"output"`
}

// pretend makes up a reply's usage from its words: a thousand tokens of
// cached prompt and ten of fresh prompt per word asked, one per word said.
func pretend(s app.SessionRef, prompt, reply string) *usage {
	return &usage{
		At:     time.Now(),
		Cwd:    s.Cwd,
		Model:  cmp.Or(s.Model, Model),
		Input:  10 * int64(len(strings.Fields(prompt))),
		Cached: 1000,
		Output: int64(len(strings.Fields(reply))),
	}
}

// Ledger lists the transcripts in Dir.
func (a Agent) Ledger(context.Context) ([]app.LedgerFile, error) {
	files, err := filepath.Glob(filepath.Join(a.Dir, "*.jsonl"))
	if err != nil {
		return nil, err
	}
	var out []app.LedgerFile
	for _, f := range files {
		out = append(out, app.LedgerFile{Path: f, Native: strings.TrimSuffix(filepath.Base(f), ".jsonl"), Main: true})
	}
	return out, nil
}

// Meter reads the usage on agent lines.
func (Agent) Meter() app.Meter { return meter{} }

type meter struct{}

func (meter) State() []byte         { return nil }
func (meter) Resume(_ []byte) error { return nil }

func (meter) Line(b []byte) []app.Usage {
	var l line
	if json.Unmarshal(b, &l) != nil || l.Role != "agent" || l.Usage == nil {
		return nil
	}
	u := l.Usage
	return []app.Usage{{
		ID: l.ID, At: u.At, Provider: "anthropic", Model: cmp.Or(u.Model, Model), Cwd: u.Cwd,
		Tokens: app.Tokens{Input: u.Input, CacheRead: u.Cached, Output: u.Output},
	}}
}

// Models are the default and two models the prices know, which only
// change what a reply pretends to have cost.
func (Agent) Models(context.Context) ([]*apppb.Model, error) {
	efforts := func() []*apppb.Effort {
		return []*apppb.Effort{{Id: "low", Name: "Low"}, {Id: "medium", Name: "Medium"}, {Id: "high", Name: "High"}}
	}
	return []*apppb.Model{
		{Id: "", Name: "Default", Description: "Sonnet 5.5", StandsFor: "Sonnet", Efforts: efforts(), DefaultEffort: "medium"},
		{Id: "claude-opus-5-5", Name: "Opus", Description: "Opus 5.5, for harder work", Efforts: efforts(), DefaultEffort: "high"},
		{Id: "claude-haiku-5-5", Name: "Haiku", Description: "Haiku 5.5, the fastest", Efforts: efforts(), DefaultEffort: "low"},
	}, nil
}
