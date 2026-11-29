package app

import (
	"context"
	"strings"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// guestBlobs serves guests the blobs of what a share lets them see.
type guestBlobs struct{ a *App }

func (s guestBlobs) ReadBlob(ctx context.Context, peer keywire.Peer, name string, variant []byte) ([]byte, bool, error) {
	a := s.a
	_, g, rest, err := a.guestName(ctx, peer, name)
	if err != nil {
		return nil, false, err
	}
	if rest == "" || strings.HasPrefix(rest, subagentPrefix) && g.GetScope().GetSnapshot() != "" {
		return nil, false, forbidden()
	}
	// Resolve against the scoped log before touching the underlying blob source.
	found := false
	for from := uint64(0); ; {
		page, err := a.ReadLog(ctx, peer, sharePrefix(peer)+"transcript", from, 256, 1<<20)
		if err != nil {
			return nil, false, err
		}
		for _, b := range page.Entries {
			it := &apppb.Item{}
			if err := proto.Unmarshal(b, it); err != nil {
				return nil, false, err
			}
			if itemNamesBlob(it, name, g.GetSession(), sharePrefix(peer)) {
				found = true
				break
			}
		}
		from += uint64(len(page.Entries))
		if found || from >= page.Head || len(page.Entries) == 0 {
			break
		}
	}
	if !found && g.GetScope().GetSnapshot() == "" {
		rows, err := a.ViewRows(ctx, peer, sharePrefix(peer)+"live", 0, 1024, 4<<20)
		if err == nil {
			for _, e := range rows.Rows {
				it := &apppb.Item{}
				if proto.Unmarshal(e.Data, it) == nil && itemNamesBlob(it, name, g.GetSession(), sharePrefix(peer)) {
					found = true
					break
				}
			}
		}
	}
	if !found {
		return nil, false, forbidden()
	}
	if snapshot := g.GetScope().GetSnapshot(); snapshot != "" {
		var data []byte
		var ok bool
		err := a.srv.Update(ctx, func(tx state.Tx) error {
			var err error
			data, ok, err = readShareBlob(tx, snapshot+"/"+rest)
			return err
		})
		if side := fitVariant(variant); ok && side > 0 {
			data = a.imageFit.fit(ctx, name, data, side)
		}
		return data, ok, err
	}
	if strings.HasPrefix(rest, subagentPrefix) {
		return subagents{a}.ReadBlob(ctx, peer, rest, nil)
	}
	return a.ReadBlob(ctx, peer, rest, variant)
}
func itemNamesBlob(it *apppb.Item, name, session, prefix string) bool {
	for _, im := range images(it) {
		if im.GetBlob() == name {
			return true
		}
	}
	call := it.GetToolCall()
	return call.GetKind() == apppb.ToolKind_TOOL_KIND_DELEGATE && name == prefix+subagentPrefix+session+"/"+call.GetCallId()
}
