package app

import (
	"context"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	inviteQuery  = "invite"
	handoffQuery = "handoff"
)

// inviter answers the "invite" query.
type inviter struct{ a *App }

func (i inviter) Query(_ context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	var q apppb.OpenInvite
	if err := proto.Unmarshal(args, &q); err != nil {
		return nil, invalid("malformed invite query")
	}
	if i.a.Devices == nil {
		return nil, noDevices()
	}
	if i.a.temporary(peer) {
		return nil, temporaryForbidden()
	}
	links, reach, expires, err := i.a.Devices.Invite()
	if err != nil {
		return nil, err
	}
	return proto.Marshal(&apppb.Invite{Links: links, ExpiresMs: expires.UnixMilli(), Reach: reach})
}

// handoffOpener answers the "handoff" query.
type handoffOpener struct{ a *App }

func (h handoffOpener) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	var q apppb.OpenHandoff
	if err := proto.Unmarshal(args, &q); err != nil || !validID(q.GetSession()) {
		return nil, invalid("malformed handoff query")
	}
	if h.a.Devices == nil {
		return nil, noDevices()
	}
	if !device(peer) || h.a.temporary(peer) {
		return nil, temporaryForbidden()
	}
	if err := h.a.srv.Update(ctx, func(tx state.Tx) error {
		_, err := loadSession(tx, q.GetSession())
		return err
	}); err != nil {
		return nil, err
	}
	id, links, expires, err := h.a.Devices.Handoff(q.GetSession())
	if err != nil {
		return nil, err
	}
	return proto.Marshal(&apppb.Handoff{Id: id, Links: links, ExpiresMs: expires.UnixMilli()})
}
