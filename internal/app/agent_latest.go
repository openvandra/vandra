package app

import (
	"context"
	"fmt"
	"math/rand/v2"
	"time"

	"github.com/Bowl42/vandra/internal/app/internal/agentcatalog"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

const (
	// latestEvery is how often the newest releases of the agents added are
	// asked for, give or take latestJitter, so that Nodes do not ask at
	// once.
	latestEvery  = 6 * time.Hour
	latestJitter = 30 * time.Minute
)

// releaseChecker asks src for its newest release and compares it with
// installed, sending nothing but the request for src.
type releaseChecker func(ctx context.Context, src agentcatalog.Source, installed string) *apppb.AgentLatest

// latestLoop checks the newest releases at once, then about every
// latestEvery and on "agent.refresh", until ctx ends.
func (m *manager) latestLoop(ctx context.Context) {
	for {
		m.checkLatest(ctx)
		wait := time.NewTimer(latestEvery - latestJitter + rand.N(2*latestJitter))
		select {
		case <-ctx.Done():
			wait.Stop()
			return
		case <-wait.C:
		case <-m.latestPoke:
			wait.Stop()
		}
	}
}

// checkLatest asks, for each installation of an added agent whose method
// is known, its method's source for the newest release, each source once.
func (m *manager) checkLatest(ctx context.Context) {
	if m.check == nil {
		return
	}
	configs, err := m.configs(ctx)
	if err != nil {
		return
	}
	// Asked once each, by kind, URL and channel.
	asked := map[string]*apppb.AgentLatest{}
	latest := map[string]map[string]*apppb.AgentLatest{}
	m.mu.Lock()
	found := m.found
	m.mu.Unlock()
	for _, c := range configs {
		r, ok := m.recipe(c.GetRecipe())
		if c.GetRemoved() || !ok {
			continue
		}
		for _, o := range found[c.GetId()] {
			inst := o.Installation
			method, ok := methodFor(r, inst.GetMethod())
			if !ok {
				continue
			}
			src := method.Latest
			if m.source != nil {
				src = m.source(r, method)
			}
			if src.Kind == agentcatalog.SourceNone {
				continue
			}
			key := fmt.Sprint(src.Kind) + "\x00" + src.URL + "\x00" + src.Channel
			l := asked[key]
			if l == nil {
				l = m.check(ctx, src, inst.GetVersion())
				asked[key] = l
			}
			l = &apppb.AgentLatest{Version: l.GetVersion(), CheckedMs: l.GetCheckedMs(), Problem: l.GetProblem()}
			if l.Version != "" {
				l.Newer = m.newer(inst.GetVersion(), l.Version)
			}
			if latest[c.GetId()] == nil {
				latest[c.GetId()] = map[string]*apppb.AgentLatest{}
			}
			latest[c.GetId()][inst.GetId()] = l
		}
	}
	if ctx.Err() != nil {
		return
	}
	m.mu.Lock()
	m.latest = latest
	problems := m.problems
	m.mu.Unlock()
	_ = m.publishFound(ctx, found, problems)
}
