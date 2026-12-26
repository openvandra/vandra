package app

import (
	"context"
	"strings"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func (a *App) ReadLog(ctx context.Context, peer keywire.Peer, name string, from uint64, limit, maxBytes int) (state.LogPage, error) {
	_, g, rest, err := a.guestName(ctx, peer, name)
	if err != nil {
		return state.LogPage{}, err
	}
	if rest == "live" {
		return a.guestLive(ctx, peer, g, name, from, limit, maxBytes)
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

// guestLive serves a share that goes on the live log of its session, as
// "live-log/<session>" is served, its items' blobs named under the share.
func (a *App) guestLive(ctx context.Context, peer keywire.Peer, g *apppb.Grant, name string, from uint64, limit, maxBytes int) (state.LogPage, error) {
	if g.GetScope().GetSnapshot() != "" {
		return state.LogPage{}, forbidden()
	}
	if anchor := g.GetScope().GetFrom(); anchor != "" {
		if _, _, err := a.fromOffset(ctx, g.GetSession(), anchor); err != nil {
			return state.LogPage{}, err
		}
	}
	a.liveFollowers.add(g.GetSession(), name)
	p, err := a.liveLogs.ReadLog(ctx, peer, liveLog(g.GetSession()), from, limit, maxBytes)
	if err != nil {
		return p, err
	}
	prefix := sharePrefix(peer)
	for i, b := range p.Entries {
		e := &apppb.LiveEntry{}
		if proto.Unmarshal(b, e) != nil || e.GetWhole() == nil {
			continue
		}
		guestItem(e.GetWhole(), prefix)
		p.Entries[i], _ = proto.Marshal(e)
	}
	return p, nil
}

func sharePrefix(peer keywire.Peer) string { return "share/" + hexShare(peer.Guest.Share) + "/" }
func rewriteLogBlobs(entries [][]byte, prefix string) {
	for i, b := range entries {
		it := &apppb.Item{}
		if proto.Unmarshal(b, it) != nil {
			continue
		}
		guestItem(it, prefix)
		entries[i], _ = proto.Marshal(it)
	}
}

// guestItem is it as a guest reads it: its blobs named under the share
// (prefix), and a link the agent offered left out (hideLink).
func guestItem(it *apppb.Item, prefix string) {
	hideLink(it)
	rewriteItemBlobs(it, prefix)
}

// hideLink leaves the link out of it if it is a call offering one, as it
// may carry a sign-in that is the Network's own devices' alone: what a
// guest or a token reads.
func hideLink(it *apppb.Item) {
	if c := it.GetToolCall(); c != nil && offersLink(c) {
		c.Input, c.InputTruncated, c.Title = "", false, "request_link"
	}
}

// offersLink says whether c is a call of the Node's request_link, however
// its agent names it: an ACP agent's call is of a kind ("execute",
// "other"), the tool named in its title alone, in one of the forms agy
// writes; a title that merely mentions it, as a command's might, is not.
func offersLink(c *apppb.ToolCall) bool {
	switch c.GetTitle() {
	case "MCP Tool request_link", "Run mcp_vandra_request_link":
		return true
	}
	return c.GetNodeTool() == "request_link" || strings.Contains(c.GetTool(), "request_link")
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
