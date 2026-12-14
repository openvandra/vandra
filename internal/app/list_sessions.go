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

func listedMemory(s *apppb.Session) string {
	if s.GetAgent() != "claude" || s.GetNativeTerminal() {
		return ""
	}
	return cmp.Or(s.GetClaudeAutoMemory(), "default")
}

type sessionLister struct{ a *App }

func (l sessionLister) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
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
		version   uint64
		native    string
		compacted int64
		s         *apppb.ListedSession
	}
	// A token lists the sessions its scope reaches, kept before the limit
	// is: what it does not reach neither takes its place nor is counted.
	reaches := func(*apppb.Session) bool { return true }
	if t, ok := tokenFrom(ctx, peer); ok {
		reaches = func(s *apppb.Session) bool { return l.a.scopeReaches(t.GetScope(), s) }
	}
	enabled := true
	row, ok, err := l.a.srv.Get(ctx, compactPolicies, "default")
	if err != nil {
		return nil, err
	}
	if ok {
		var policy apppb.CompactPolicy
		if err := proto.Unmarshal(row.Data, &policy); err != nil {
			return nil, err
		}
		enabled = policy.GetEnabled()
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
			if e.Deleted || proto.Unmarshal(e.Data, &s) != nil || s.GetUnlisted() || !reaches(&s) {
				continue
			}
			mode := s.GetCompactPriority()
			if mode == "" {
				mode = "inherit"
			}
			effective := mode == "on" || mode == "inherit" && enabled
			all = append(all, changed{e.Version, s.GetNative(), s.GetCompactedMs(), &apppb.ListedSession{
				Compactions: &apppb.CompactStatus{Mode: mode, Enabled: proto.Bool(effective), CompactedBefore: proto.Bool(s.CompactedBefore), Count: proto.Uint32(0)},
				Id:          s.GetId(), Title: s.GetTitle(), Agent: s.GetAgent(), Model: s.GetModel(), Effort: s.GetEffort(), ClaudeAutoMemory: listedMemory(&s),
				Parent: s.Parent, Depth: s.Depth, State: s.GetState(), Cwd: s.GetCwd(), CreatedMs: s.GetCreatedMs(),
				Provider: s.GetProvider(), Permission: s.GetPermission(), PermissionRevision: s.GetPermissionRevision(),
				Uri: l.a.sessionURI(s.GetId()), ActiveMs: max(s.GetCreatedMs(), s.GetActiveMs(), s.GetStoppedMs()),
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
	batches := map[string]*windowBatch{}
	for _, c := range all[:min(len(all), limit)] {
		if c.native == "" {
			continue
		}
		row, ok, err := l.a.srv.Get(ctx, usage, pastID(c.s.GetAgent(), c.native))
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		u := addContext(c.s, row.Data, c.compacted)
		if u == nil {
			continue
		}
		agent := c.s.GetAgent()
		w, ok := as[ContextWindowResolver](l.a.agent(agent))
		if !ok {
			continue
		}
		if batches[agent] == nil {
			batches[agent] = &windowBatch{agent: w}
		}
		batches[agent].add(c.s, u)
	}
	for _, b := range batches {
		if err := b.resolve(ctx, l.a); err != nil {
			return nil, err
		}
	}
	out := &apppb.ListedSessions{}
	size := 0
	for _, c := range all {
		if len(out.Sessions) == limit {
			out.Partial = true
			break
		}
		if err := l.addPending(ctx, c.s); err != nil {
			return nil, err
		}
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

func addContext(s *apppb.ListedSession, data []byte, compacted int64) *apppb.SessionUsage {
	u := currentContext(data, compacted)
	if u == nil {
		return nil
	}
	s.ContextTokens = proto.Int64(u.GetContext())
	if u.GetWindow() > 0 && !u.GetEstimatedWindow() {
		setWindow(s, u.GetWindow())
	}
	return u
}

func setWindow(s *apppb.ListedSession, n int64) {
	s.ContextWindow = proto.Int64(n)
	s.ContextPercent = proto.Float64(100 * float64(s.GetContextTokens()) / float64(n))
}

// The ledger can lag the turn. A subagent updating the total does not
// make an old prompt a measurement of the new context.
func currentContext(data []byte, compacted int64) *apppb.SessionUsage {
	var u apppb.SessionUsage
	if proto.Unmarshal(data, &u) != nil || u.GetContext() <= 0 || (compacted > 0 && u.GetContextMs() <= compacted) {
		return nil
	}
	return &u
}
