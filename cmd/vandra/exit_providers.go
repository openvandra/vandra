package main

import (
	"context"
	"errors"
	"os"

	"github.com/Bowl42/vandra/internal/apppb"
	"github.com/Bowl42/vandra/internal/bridge"
)

func (e *exitEngines) Resolve(_ context.Context, agent, id string) (*bridge.Provider, error) {
	for _, entry := range e.providers {
		if entry.Agent == agent && entry.Provider.ID == id {
			p := entry.Provider
			info, err := os.Stat(p.SecretFile)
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
