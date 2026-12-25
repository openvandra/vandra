package app

import (
	"cmp"
	"context"
	"slices"
	"sync/atomic"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const requestListQuery = "request.list"

// Only the local leg of a token query may expose raw tool arguments.
// A forwarded call never inherits this process-local context value.
type localRequestListKey struct{}

// requestInputReadKey holds the *atomic.Bool a token call's record takes
// requestInput from: set when the local leg's answer carried raw input.
type requestInputReadKey struct{}

// mayReadRequestInput says whether t may read the raw input of the
// permission requests its scope reaches, on the Node holding them:
// CONTROL and above, or a READ token made with requestInput, which may
// read it and do nothing more than READ.
func mayReadRequestInput(t *apppb.Token) bool {
	return t.GetLevel() >= apppb.TokenLevel_TOKEN_LEVEL_CONTROL ||
		t.GetLevel() == apppb.TokenLevel_TOKEN_LEVEL_READ && t.GetRequestInput()
}

// requestLister answers "request.list" for this Node: the requests a
// token's caller may answer, of its sessions the token's scope reaches,
// oldest first. The Node the token was presented at asks each its scope
// reaches (fanOutTokenQuery).
type requestLister struct{ a *App }

func (l requestLister) Query(ctx context.Context, peer keywire.Peer, _ []byte) ([]byte, error) {
	t, ok := tokenFrom(ctx, peer)
	if !ok {
		return nil, forbidden()
	}
	node := l.a.nodeURI()
	local, _ := ctx.Value(localRequestListKey{}).(bool)
	includeInput := local && mayReadRequestInput(t)
	inputRead := false
	var listed []*apppb.ListedRequest
	reached := map[string]bool{}
	err := l.a.eachEntity(ctx, requests, func(b []byte) {
		r := &apppb.Request{}
		if proto.Unmarshal(b, r) != nil || r.GetAnswer() != nil {
			return
		}
		item := listedRequest(r)
		if item == nil {
			return
		}
		in, seen := reached[r.GetSessionId()]
		if !seen {
			s, ok := l.a.storedSession(ctx, r.GetSessionId())
			in = ok && l.a.scopeReaches(t.GetScope(), s)
			reached[r.GetSessionId()] = in
		}
		if in {
			if p := item.GetPermission(); includeInput && p != nil {
				p.Input = proto.String(r.GetPermission().GetInput())
				p.InputTruncated = proto.Bool(r.GetPermission().GetInputTruncated())
				inputRead = true
			}
			item.Session, item.Node = l.a.sessionURI(r.GetSessionId()), node
			listed = append(listed, item)
		}
	})
	if err != nil {
		return nil, err
	}
	if read, ok := ctx.Value(requestInputReadKey{}).(*atomic.Bool); ok && inputRead {
		read.Store(true)
	}
	slices.SortFunc(listed, func(x, y *apppb.ListedRequest) int {
		return cmp.Or(cmp.Compare(x.GetCreatedMs(), y.GetCreatedMs()), cmp.Compare(x.GetId(), y.GetId()))
	})
	out := &apppb.ListedRequests{Requests: []*apppb.ListedRequest{}}
	size := 0
	for _, r := range listed {
		n := proto.Size(r) + 4
		if size+n > state.DefaultLimits().MaxQueryResult-16 {
			out.Partial = true
			break
		}
		out.Requests = append(out.Requests, r)
		size += n
	}
	return proto.Marshal(out)
}

// listedRequest is r as a token's caller sees it, or nil for one only a
// device answers: a secret, a session to start, or what the Node asks.
func listedRequest(r *apppb.Request) *apppb.ListedRequest {
	out := &apppb.ListedRequest{Id: r.GetId(), Session: r.GetSessionId(), CreatedMs: r.GetCreatedMs()}
	switch k := r.GetKind().(type) {
	case *apppb.Request_Permission:
		p := k.Permission
		if p.GetNode() {
			return nil
		}
		out.Kind = &apppb.ListedRequest_Permission{Permission: &apppb.ListedPermission{
			Tool: p.GetTool(), Title: p.GetTitle(), Detail: p.GetDetail(), Options: p.GetOptions(),
		}}
	case *apppb.Request_Questions:
		out.Kind = &apppb.ListedRequest_Questions{Questions: k.Questions}
	default:
		return nil
	}
	return out
}
