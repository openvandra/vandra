package app

import (
	"context"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/exit"
)

func exitTestAddresses(t *testing.T, urls ...string) []string {
	t.Helper()
	var addresses []string
	for _, address := range urls {
		u, err := url.Parse(address)
		if err != nil {
			t.Fatal(err)
		}
		addresses = append(addresses, u.Host)
	}
	return addresses
}

func (f *exitFixture) dialAddresses(t *testing.T) []string {
	t.Helper()
	return exitTestAddresses(t, append(append([]string{}, f.offer.Endpoints...), f.offer.Relays...)...)
}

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
func (h *fixtureExitHost) Begin(ctx context.Context, p keywire.Peer, o *apppb.EngineOpen) (context.Context, func(*apppb.BridgeUsage) bool, error) {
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
