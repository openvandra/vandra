package app

import (
	"context"
	"testing"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

type authorityExitHost struct {
	ExitHost
	calls int
}

func (h *authorityExitHost) Engines(context.Context, []ExitProvider) (*apppb.Engines, error) {
	h.calls++
	return &apppb.Engines{}, nil
}
func (h *authorityExitHost) Offer(context.Context, *apppb.CreateExitOffer, []ExitProvider) ([]byte, error) {
	h.calls++
	return nil, nil
}
func (h *authorityExitHost) Revoke(context.Context, []byte) error               { h.calls++; return nil }
func (h *authorityExitHost) Grants(context.Context) ([]*apppb.ExitGrant, error) { return nil, nil }
func (h *authorityExitHost) SetExpiry(context.Context, *apppb.SetExitGrantExpiry) error {
	h.calls++
	return nil
}

func TestExitLendingRequiresCurrentPermanentStanding(t *testing.T) {
	f := newFixture(t)
	f.stop()
	devices := newFakeDevices()
	f.app.Devices = devices
	host := &authorityExitHost{}
	f.app.ExitHost = host
	permanent, temporary := peerOf(1, keywire.RoleMember), peerOf(2, keywire.RoleMember)
	devices.standings[permanent.Key.String()] = "member"
	devices.standings[temporary.Key.String()] = "temporary"
	revoke, _ := proto.Marshal(&apppb.RevokeExitGrant{Id: make([]byte, 16)})
	expiry, _ := proto.Marshal(&apppb.SetExitGrantExpiry{Id: make([]byte, 16), NoExpiry: true})
	for _, q := range []struct {
		name string
		data []byte
	}{{"exit.offer", nil}, {"exit.hostEngines", nil}, {"exit.revoke", revoke}, {"exit.setExpiry", expiry}} {
		handler := exitGrantQuery{f.app, q.name}
		if _, err := handler.Query(f.ctx, temporary, q.data); rejected(err) != "forbidden" {
			t.Fatalf("temporary %s: %v", q.name, err)
		}
		devices.standings[permanent.Key.String()] = "member"
		if _, err := handler.Query(f.ctx, permanent, q.data); err != nil {
			t.Fatalf("permanent %s: %v", q.name, err)
		}
		delete(devices.standings, permanent.Key.String())
		if _, err := handler.Query(f.ctx, permanent, q.data); rejected(err) != "forbidden" {
			t.Fatalf("lost standing %s: %v", q.name, err)
		}
	}
	if host.calls != 4 {
		t.Fatalf("unauthorized host calls: %d", host.calls)
	}
}
