package app

import (
	"context"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const nodeListQuery = "node.list"

var nodeListBudget = state.DefaultLimits().MaxQueryResult - 16

// nodeLister answers "node.list" for a token: the Nodes its scope reaches,
// with minimal identity and current reachability.
type nodeLister struct{ a *App }

func (l nodeLister) Query(ctx context.Context, peer keywire.Peer, _ []byte) ([]byte, error) {
	t, ok := tokenFrom(ctx, peer)
	if !ok {
		return nil, forbidden()
	}
	a := l.a
	_, self := a.self()
	selfItem := func() *apppb.ListedNode {
		return &apppb.ListedNode{
			Id:     uri.ID(self).String(),
			Name:   a.nodeName(self),
			Uri:    a.nodeURIOf(self),
			Self:   proto.Bool(true),
			Online: proto.Bool(true),
		}
	}
	otherItem := func(o NodeInfo) *apppb.ListedNode {
		return &apppb.ListedNode{
			Id:     uri.ID(o.ID).String(),
			Name:   o.Name,
			Uri:    a.nodeURIOf(o.ID),
			Self:   proto.Bool(false),
			Online: proto.Bool(o.Online),
		}
	}
	out := &apppb.ListedNodes{Nodes: []*apppb.ListedNode{}}
	size := 0
	appendNode := func(item *apppb.ListedNode) bool {
		n := proto.Size(item) + 4
		if size+n > nodeListBudget {
			out.Partial = true
			return false
		}
		out.Nodes = append(out.Nodes, item)
		size += n
		return true
	}
	if scoped, ok := a.scopeNode(t.GetScope()); ok {
		if a.isSelf(scoped) {
			appendNode(selfItem())
		} else if a.Nodes != nil {
			for _, o := range a.Nodes.Others() {
				if o.ID == scoped {
					appendNode(otherItem(o))
					break
				}
			}
		}
		return proto.Marshal(out)
	}
	if appendNode(selfItem()) && a.Nodes != nil {
		for _, o := range a.Nodes.Others() {
			if !appendNode(otherItem(o)) {
				break
			}
		}
	}
	return proto.Marshal(out)
}
