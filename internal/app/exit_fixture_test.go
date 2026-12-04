package app

import (
	"context"
	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"github.com/Bowl42/vandra/internal/exit"
	"sync/atomic"
	"time"
)

type fixtureExitEngines struct{ exitAdapter }

func (e fixtureExitEngines) Available(ctx context.Context, id string) (bool, bool) {
	return e.a.answersBridges(ctx, id)
}

type fixtureExitHost struct{ current atomic.Pointer[exit.Host] }

func (h *fixtureExitHost) Accept(ctx context.Context, q keywire.AcceptRequest) ([]byte, error) {
	return h.current.Load().Accept(ctx, q)
}
func (h *fixtureExitHost) Admit(id [16]byte, g keywire.Grantee) ([]byte, time.Time, bool) {
	return h.current.Load().Admit(id, g)
}
func (h *fixtureExitHost) Peer(p keywire.Peer) error { return h.current.Load().Peer(p) }
func (h *fixtureExitHost) Open(p keywire.Peer, o *apppb.EngineOpen) error {
	return h.current.Load().Open(p, o)
}
func (h *fixtureExitHost) Begin(ctx context.Context, p keywire.Peer, o *apppb.EngineOpen) (context.Context, func(*apppb.BridgeUsage), error) {
	return h.current.Load().Begin(ctx, p, o)
}
func (h *fixtureExitHost) Use(ctx context.Context, a, p string) error {
	return h.current.Load().Use(ctx, a, p)
}
func (h *fixtureExitHost) AnswersBridges(ctx context.Context, a string) (bool, bool) {
	return h.current.Load().AnswersBridges(ctx, a)
}
func (h *fixtureExitHost) Authorize(ctx context.Context, r state.AuthRequest) error {
	return h.current.Load().Authorize(ctx, r)
}
