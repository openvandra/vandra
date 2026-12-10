package app

import (
	"cmp"
	"context"
	"slices"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	listSessionsQuery = "session.list"
	maxListed         = 500
)

type sessionLister struct{ a *App }

func (l sessionLister) Query(ctx context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	var q apppb.ListSessions
	if err := proto.Unmarshal(args, &q); err != nil {
		return nil, invalid("malformed sessions query")
	}
	if q.GetScope() != "" || q.GetQuery() != "" {
		return nil, invalid("scope and query are for sessions' agents: this lists this Node's sessions")
	}
	limit := int(q.GetLimit())
	if limit == 0 || limit > maxListed {
		limit = maxListed
	}
	type changed struct {
		version uint64
		s       *apppb.ListedSession
	}
	var all []changed
	var after uint64
	for {
		page, err := l.a.srv.Read(ctx, sessions, after, sessionPage, 4<<20)
		if err != nil {
			return nil, err
		}
		for _, e := range page.Rows {
			after = e.Version
			var s apppb.Session
			if e.Deleted || proto.Unmarshal(e.Data, &s) != nil || s.GetUnlisted() {
				continue
			}
			all = append(all, changed{e.Version, &apppb.ListedSession{
				Id: s.GetId(), Title: s.GetTitle(), Agent: s.GetAgent(), Model: s.GetModel(), Effort: s.GetEffort(),
				State: s.GetState(), Cwd: s.GetCwd(), CreatedMs: s.GetCreatedMs(),
			}})
		}
		// Kept to the latest as the pages go by, one more than the limit to
		// tell whether it left any out.
		slices.SortFunc(all, func(x, y changed) int { return cmp.Compare(y.version, x.version) })
		all = all[:min(len(all), limit+1)]
		if len(page.Rows) == 0 || after >= page.Head {
			break
		}
	}
	out := &apppb.ListedSessions{}
	size := 0
	for _, c := range all {
		// Each entry costs its size plus a tag and a length prefix.
		n := proto.Size(c.s) + 4
		if len(out.Sessions) == limit || size+n > state.DefaultLimits().MaxQueryResult-16 {
			out.Partial = true
			break
		}
		out.Sessions = append(out.Sessions, c.s)
		size += n
	}
	return proto.Marshal(out)
}
