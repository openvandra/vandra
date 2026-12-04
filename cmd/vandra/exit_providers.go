package main

import (
	"context"
	"errors"
	"net/url"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/vandra/internal/apppb"
	"github.com/Bowl42/vandra/internal/bridge"
	"github.com/Bowl42/vandra/internal/exit"
)

func (e *exitEngines) Resolve(_ context.Context, agent, id string) (*bridge.Provider, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, entry := range e.providers {
		if entry.Agent == agent && entry.Provider.ID == id {
			p := entry.Provider
			f, err := openExitProviderFile(p.SecretFile, true)
			if err != nil {
				return nil, err
			}
			info, err := f.Stat()
			_ = f.Close()
			if err != nil {
				return nil, err
			}
			if !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > 8<<10 {
				return nil, errors.New("provider key must be a regular file of 1 to 8192 bytes")
			}
			return &p, nil
		}
	}
	return nil, errors.New("exit provider is unavailable")
}
func (e *exitEngines) With(agent string, p *apppb.Provider) (*bridge.Provider, error) {
	return e.Resolve(context.Background(), agent, p.Id)
}
func (e *exitEngines) Stored(context.Context) []*apppb.Provider {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := []*apppb.Provider{}
	seen := map[string]bool{}
	for _, entry := range e.providers {
		p := entry.Provider
		if !seen[p.ID] {
			out = append(out, &apppb.Provider{Id: p.ID, Name: p.Name, Kind: p.Kind})
			seen[p.ID] = true
		}
	}
	return out
}
func (e *exitEngines) BridgeLimits(string, *bridge.Provider) func(context.Context, []*apppb.LimitWindow) error {
	return nil
}

func validExitProvider(entry exitProvider) bool {
	p := entry.Provider
	if entry.Agent != "claude" && entry.Agent != "codex" || !exit.ValidProviderID(p.ID) || !keywire.ValidName(p.Name) || p.Name == "" || p.SecretFile == "" || len(p.Models) > 32 {
		return false
	}
	for _, model := range p.Models {
		if model == "" || len(model) > 128 {
			return false
		}
	}
	switch p.Kind {
	case apppb.ProviderKind_PROVIDER_KIND_ACCOUNT:
		return entry.Agent == "claude" && p.BaseURL == "" && p.Dialect == ""
	case apppb.ProviderKind_PROVIDER_KIND_ENDPOINT:
		u, err := url.Parse(p.BaseURL)
		return err == nil && u.Host != "" && u.User == nil && u.Fragment == "" && (u.Scheme == "http" || u.Scheme == "https") && len(p.BaseURL) <= 2048 && p.Dialect != ""
	}
	return false
}
