package app

import (
	"context"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func (a *App) ReadLog(ctx context.Context, peer keywire.Peer, name string, from uint64, limit, maxBytes int) (state.LogPage, error) {
	_, g, rest, err := a.guestName(ctx, peer, name)
	if err != nil {
		return state.LogPage{}, err
	}
	if rest != "transcript" {
		return state.LogPage{}, forbidden()
	}
	if snapshot := g.GetScope().GetSnapshot(); snapshot != "" {
		var data []byte
		err := a.srv.Update(ctx, func(tx state.Tx) error { var err error; data, _, err = readShareBlob(tx, snapshot); return err })
		if err != nil {
			return state.LogPage{}, err
		}
		items := &apppb.Items{}
		if err := proto.Unmarshal(data, items); err != nil {
			return state.LogPage{}, err
		}
		p, err := pageItems(items.GetItems(), []byte(snapshot), from, limit, maxBytes)
		rewriteLogBlobs(p.Entries, sharePrefix(peer))
		return p, err
	}
	start := uint64(0)
	var epoch []byte
	if anchor := g.GetScope().GetFrom(); anchor != "" {
		start, epoch, err = a.fromOffset(ctx, g.GetSession(), anchor)
		if err != nil {
			return state.LogPage{}, err
		}
	}
	offset := start + from
	if offset < start {
		offset = ^uint64(0)
	}
	a.followers.add(g.GetSession(), name)
	p, err := a.transcripts.readLog(ctx, transcript(g.GetSession()), offset, limit, maxBytes)
	if err != nil {
		return p, err
	}
	if epoch != nil && string(epoch) != string(p.Epoch[:]) {
		return state.LogPage{}, forbidden()
	}
	p.Start = 0
	p.Head -= min(start, p.Head)
	rewriteLogBlobs(p.Entries, sharePrefix(peer))
	return p, nil
}
func sharePrefix(peer keywire.Peer) string { return "share/" + hexShare(peer.Guest.Share) + "/" }
func rewriteLogBlobs(entries [][]byte, prefix string) {
	for i, b := range entries {
		it := &apppb.Item{}
		if proto.Unmarshal(b, it) != nil {
			continue
		}
		rewriteItemBlobs(it, prefix)
		entries[i], _ = proto.Marshal(it)
	}
}
func rewriteItemBlobs(it *apppb.Item, prefix string) {
	for _, im := range images(it) {
		if im.GetBlob() != "" {
			im.Blob = prefix + im.GetBlob()
		}
	}
	if proto.Size(it) > state.DefaultLimits().MaxValue {
		for _, im := range images(it) {
			im.Blob = ""
		}
	}
}
