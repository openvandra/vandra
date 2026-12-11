package app

import (
	"cmp"
	"context"
	"slices"
	"sync"
	"time"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/vandra/internal/app/internal/api"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/dynamicpb"
)

// fanned are the token methods asked of every Node a token's scope
// reaches, their answers merged.
var fanned = map[string]bool{"session.list": true, "session.search": true}

// The bounds of asking several Nodes: how many at once, and how long each.
const (
	fanOutWidth = 8
	fanOutWait  = 10 * time.Second
)

// scopeNodes are the Nodes scope reaches: the one it names, or every Node
// of the Network, this one first.
func (a *App) scopeNodes(scope *apppb.TokenScope) []keywire.NodeID {
	if n, ok := a.scopeNode(scope); ok {
		return []keywire.NodeID{n}
	}
	_, self := a.self()
	nodes := []keywire.NodeID{self}
	if a.Nodes != nil {
		for _, o := range a.Nodes.Others() {
			nodes = append(nodes, o.ID)
		}
	}
	return nodes
}

// fanAnswer is what one Node answered.
type fanAnswer struct {
	node   keywire.NodeID
	answer []byte
	err    error
}

// fanOut makes a token's query of m, payload, at each of nodes, at most
// fanOutWidth at once and each within fanOutWait, and answers what each
// answered, in nodes' order.
func (a *App) fanOut(ctx context.Context, t *apppb.Token, m *api.Method, nodes []keywire.NodeID, payload []byte) []fanAnswer {
	out := make([]fanAnswer, len(nodes))
	slots := make(chan struct{}, fanOutWidth)
	var wg sync.WaitGroup
	for i, n := range nodes {
		wg.Go(func() {
			select {
			case slots <- struct{}{}:
			case <-ctx.Done():
				out[i] = fanAnswer{node: n, err: ctx.Err()}
				return
			}
			defer func() { <-slots }()
			ctx, cancel := context.WithTimeout(ctx, fanOutWait)
			defer cancel()
			b, err := a.tokenCallAt(ctx, n, t, m, [16]byte{}, payload)
			out[i] = fanAnswer{node: n, answer: b, err: err}
		})
	}
	wg.Wait()
	return out
}

// fanOutTokenQuery asks a token's session.list or session.search of every
// Node its scope reaches, and answers their answers merged: the latest
// first, within the request's limit, naming the Nodes that did not
// answer. A refusal of the token itself, as at its first Node, is the
// answer's.
func (a *App) fanOutTokenQuery(ctx context.Context, t *apppb.Token, m *api.Method, req *dynamicpb.Message) ([]byte, error) {
	payload, err := deterministic.Marshal(req)
	if err != nil {
		return nil, tokenRefusal("invalid", "the request could not be encoded")
	}
	answers := a.fanOut(ctx, t, m, a.scopeNodes(t.GetScope()), payload)
	var unreachable []string
	var got [][]byte
	for _, ans := range answers {
		if ans.err == nil {
			got = append(got, ans.answer)
			continue
		}
		// Another Node's refusal is its not answering for the token: one
		// of a release without tokens of the Network refuses what it
		// does not know.
		if a.isSelf(ans.node) && !unreachableErr(ans.err) {
			return nil, ans.err
		}
		unreachable = append(unreachable, a.nodeLabel(ans.node))
	}
	switch m.Name {
	case "session.list":
		var q apppb.ListSessions
		if err := remarshal(req, &q); err != nil {
			return nil, err
		}
		return proto.Marshal(mergeListed(got, int(q.GetLimit()), unreachable))
	default:
		var q apppb.Search
		if err := remarshal(req, &q); err != nil {
			return nil, err
		}
		return proto.Marshal(mergeFound(got, int(q.GetLimit()), unreachable))
	}
}

// unreachableErr says whether err is a Node's not answering, not a
// refusal of what was asked: a Node that does not yet hold the token, or
// already heard it was revoked, is named so too.
func unreachableErr(err error) bool {
	_, code, _ := apiFailure(err)
	switch code {
	case "unavailable", "timeout", "internal", "busy", "unauthenticated":
		return true
	}
	return false
}

func mergeListed(answers [][]byte, limit int, unreachable []string) *apppb.ListedSessions {
	if limit == 0 || limit > maxListed {
		limit = maxListed
	}
	out := &apppb.ListedSessions{Unreachable: unreachable}
	for _, b := range answers {
		var l apppb.ListedSessions
		if proto.Unmarshal(b, &l) == nil {
			out.Sessions = append(out.Sessions, l.GetSessions()...)
			out.Partial = out.Partial || l.GetPartial()
		}
	}
	slices.SortStableFunc(out.Sessions, func(x, y *apppb.ListedSession) int { return cmp.Compare(y.GetActiveMs(), x.GetActiveMs()) })
	if len(out.Sessions) > limit {
		out.Sessions, out.Partial = out.Sessions[:limit], true
	}
	return out
}

func mergeFound(answers [][]byte, limit int, unreachable []string) *apppb.SearchResults {
	if limit == 0 || limit > maxHits {
		limit = maxHits
	}
	out := &apppb.SearchResults{Unreachable: unreachable}
	for _, b := range answers {
		var r apppb.SearchResults
		if proto.Unmarshal(b, &r) == nil {
			out.Hits = append(out.Hits, r.GetHits()...)
			out.Partial = out.Partial || r.GetPartial()
		}
	}
	slices.SortStableFunc(out.Hits, func(x, y *apppb.SearchHit) int { return cmp.Compare(y.GetAtMs(), x.GetAtMs()) })
	out.Hits = out.Hits[:min(len(out.Hits), limit)]
	return out
}
