package app

import (
	"context"
	"slices"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

// ContextWindowResolver reports the effective windows for listed sessions.
type ContextWindowResolver interface {
	ContextWindows(context.Context, []*apppb.PluginContextWindow) ([]int64, error)
}

type windowBatch struct {
	agent    ContextWindowResolver
	sessions []*apppb.ListedSession
	entries  []*apppb.PluginContextWindow
}

func (b *windowBatch) add(s *apppb.ListedSession, u *apppb.SessionUsage) {
	e := &apppb.PluginContextWindow{
		SessionId: s.GetId(), Provider: s.GetProvider(), Model: s.GetModel(),
		ReportedModel: u.GetModel(), ReportedWindow: s.GetContextWindow(),
	}
	if u.GetEstimatedWindow() {
		e.CatalogWindow = u.GetWindow()
	}
	b.entries = append(b.entries, e)
	b.sessions = append(b.sessions, s)
}

func (b *windowBatch) providerWindows(ctx context.Context, a *App) error {
	if !slices.ContainsFunc(b.entries, func(e *apppb.PluginContextWindow) bool { return e.GetProvider() != "" }) {
		return nil
	}
	return a.srv.Update(ctx, func(tx state.Tx) error {
		for _, e := range b.entries {
			if e.Provider == "" {
				continue
			}
			id, err := movedProvider(tx, e.Provider)
			if err != nil {
				return err
			}
			p, err := loadProvider(tx, id)
			if isNotFound(err) {
				continue
			}
			if err != nil {
				return err
			}
			e.Provider = id
			e.ProviderWindow, err = a.providerWindow(tx, p, e.Model)
			if err != nil {
				return err
			}
		}
		return nil
	})
}

func (b *windowBatch) resolve(ctx context.Context, a *App) error {
	if err := b.providerWindows(ctx, a); err != nil {
		return err
	}
	// A slow or unavailable plugin must not prevent listing sessions.
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	windows, err := b.agent.ContextWindows(ctx, b.entries)
	if err == nil && ctx.Err() == nil && len(windows) == len(b.sessions) {
		for i, n := range windows {
			if n > 0 && n <= maxExitWindow {
				setWindow(b.sessions[i], n)
			}
		}
	}
	return nil
}
