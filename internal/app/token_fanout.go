package app

import (
	"cmp"
	"context"
	"slices"
	"sync"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/api"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/dynamicpb"
)

// fanned are the token methods asked of every Node a token's scope
// reaches, their answers merged.
var fanned = map[string]bool{
	processListQuery: true,
	projectListQuery: true,
	historyListQuery: true,
	"session.list":   true,
	"session.search": true,
	"request.list":   true,
	promptListQuery:  true,
}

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
	return queryNodes(ctx, nodes, payload, func(ctx context.Context, n keywire.NodeID, args []byte) ([]byte, error) {
		return a.tokenCallAt(ctx, n, t, m, [16]byte{}, args, false)
	})
}

func queryNodes(ctx context.Context, nodes []keywire.NodeID, payload []byte, fetch sessionFetch) []fanAnswer {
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
			b, err := fetch(ctx, n, payload)
			out[i] = fanAnswer{node: n, answer: b, err: err}
		})
	}
	wg.Wait()
	return out
}

// fanOutTokenQuery merges the answers of the Nodes the token reaches,
// naming those that did not answer.
func (a *App) fanOutTokenQuery(ctx context.Context, t *apppb.Token, m *api.Method, req *dynamicpb.Message) ([]byte, error) {
	var list apppb.ListSessions
	if m.Name == listSessionsQuery {
		if err := remarshal(req, &list); err != nil {
			return nil, err
		}
		if list.GetCursor() != "" {
			saved, err := a.mergedLists.resume(list.GetCursor(), t.GetId())
			if err != nil {
				return nil, err
			}
			if saved.includeArchived != list.GetIncludeArchived() || !proto.Equal(saved.scope, t.GetScope()) {
				return nil, invalid("session scope changed; start over")
			}
			if saved.archived != list.GetArchived() {
				return nil, invalid("session archive filter changed; start over")
			}
			return a.mergeListed(ctx, t, m, saved, list.GetLimit())
		}
	}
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
	case processListQuery:
		return proto.Marshal(mergeProcesses(got, unreachable))
	case projectListQuery:
		return proto.Marshal(mergeProjects(got, unreachable))
	case historyListQuery:
		return proto.Marshal(mergeHistory(got, unreachable))
	case requestListQuery:
		return proto.Marshal(a.mergeRequests(answers, unreachable))
	case promptListQuery:
		return proto.Marshal(mergePrompts(answers, unreachable))
	case listSessionsQuery:
		saved := sessionCursor{token: t.GetId(), scope: proto.CloneOf(t.GetScope()), archived: list.GetArchived(), unreachable: unreachable, includeArchived: list.GetIncludeArchived()}
		for _, ans := range answers {
			if ans.err != nil {
				continue
			}
			src := sessionSource{node: ans.node}
			if err := src.read(ans.answer); err != nil {
				return nil, err
			}
			saved.nodes = append(saved.nodes, src)
		}
		return a.mergeListed(ctx, t, m, saved, list.GetLimit())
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

func (a *App) mergeListed(ctx context.Context, t *apppb.Token, m *api.Method, saved sessionCursor, limit uint32) ([]byte, error) {
	fetch := func(ctx context.Context, node keywire.NodeID, args []byte) ([]byte, error) {
		return a.tokenCallAt(ctx, node, t, m, [16]byte{}, args, false)
	}
	out, err := a.mergeSessions(ctx, saved, limit, fetch, nil)
	if err != nil {
		return nil, err
	}
	return proto.Marshal(out)
}

// mergeRequests is every Node's requests, oldest first, within the size
// of an answer.
func (a *App) mergeRequests(answers []fanAnswer, unreachable []string) *apppb.ListedRequests {
	var all []*apppb.ListedRequest
	out := &apppb.ListedRequests{Requests: []*apppb.ListedRequest{}, Unreachable: unreachable}
	for _, ans := range answers {
		if ans.err != nil {
			continue
		}
		var l apppb.ListedRequests
		if proto.Unmarshal(ans.answer, &l) == nil {
			// Trust the transport destination, never a row's claimed Node.
			if !a.isSelf(ans.node) {
				for _, r := range l.GetRequests() {
					if p := r.GetPermission(); p != nil {
						p.Input, p.InputTruncated = nil, nil
					}
				}
			}
			all = append(all, l.GetRequests()...)
			out.Partial = out.Partial || l.GetPartial()
		}
	}
	slices.SortStableFunc(all, func(x, y *apppb.ListedRequest) int { return cmp.Compare(x.GetCreatedMs(), y.GetCreatedMs()) })
	size := 0
	for _, r := range all {
		n := proto.Size(r) + 4
		if size+n > state.DefaultLimits().MaxQueryResult-16-unreachableSize(unreachable) {
			out.Partial = true
			break
		}
		out.Requests = append(out.Requests, r)
		size += n
	}
	return out
}

func unreachableSize(names []string) int {
	n := 0
	for _, s := range names {
		n += len(s) + 4
	}
	return n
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
