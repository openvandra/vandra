package app

import (
	"cmp"
	"context"
	"slices"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	listSessionsQuery = "session.list"
	maxListed         = 500
	maxSessionRanks   = 100000
)

func listedMemory(s *apppb.Session) string {
	if s.GetAgent() != "claude" || s.GetNativeTerminal() {
		return ""
	}
	return cmp.Or(s.GetClaudeAutoMemory(), "default")
}

type changedSession struct {
	native    string
	compacted int64
	s         *apppb.ListedSession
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
	// A token lists the sessions its scope reaches, kept before the limit
	// is: what it does not reach neither takes its place nor is counted.
	reaches := func(*apppb.Session) bool { return true }
	t, token := tokenFrom(ctx, peer)
	owner := "peer:" + peer.Key.String()
	if token {
		owner = t.GetId()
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
		enabled = policy.Enabled == nil || policy.GetEnabled()
	}
	makeRow := func(s *apppb.Session, active int64) changedSession {
		mode := s.GetCompactPriority()
		if mode == "" {
			mode = "inherit"
		}
		effective := mode == "on" || mode == "inherit" && enabled
		return changedSession{s.GetNative(), s.GetCompactedMs(), &apppb.ListedSession{
			Compactions: &apppb.CompactStatus{Mode: mode, Enabled: proto.Bool(effective), CompactedBefore: proto.Bool(s.CompactedBefore), Count: proto.Uint32(0)},
			Id:          s.GetId(), Title: s.GetTitle(), Agent: s.GetAgent(), Model: s.GetModel(), Effort: s.GetEffort(), ClaudeAutoMemory: listedMemory(s),
			Parent: s.Parent, Depth: s.Depth, State: s.GetState(), Cwd: s.GetCwd(), CreatedMs: s.GetCreatedMs(),
			Provider: s.GetProvider(), Permission: s.GetPermission(), PermissionRevision: s.GetPermissionRevision(),
			Uri: l.a.sessionURI(s.GetId()), ActiveMs: active, Archived: s.GetUnlisted(),
		}}
	}
	archived := q.GetArchived()
	var order []sessionRank
	var key string
	var offset int
	var truncated bool
	if q.GetCursor() != "" {
		key, offset, err = splitPosition(q.GetCursor())
		if err != nil {
			return nil, err
		}
		saved, err := l.a.localLists.resume(key, owner)
		if err != nil {
			return nil, err
		}
		if saved.archived != archived {
			return nil, invalid("session archive filter changed; start over")
		}
		if offset >= len(saved.local) {
			return nil, invalid("invalid session offset")
		}
		if saved.includeArchived != q.GetIncludeArchived() {
			return nil, invalid("session filters changed; start over")
		}
		order, truncated = saved.local, saved.truncated
	} else {
		ranks := make(map[string]int64)
		var after uint64
		for {
			batch, err := l.a.srv.Read(ctx, sessions, after, sessionPage, 4<<20)
			if err != nil {
				return nil, err
			}
			for _, e := range batch.Rows {
				after = e.Version
				rankSession(ranks, e, archived, reaches, q.GetIncludeArchived())
			}
			// Versions arrive oldest first. Bound the working set in batches
			// without excluding more active sessions later in the scan.
			if len(ranks) >= maxSessionRanks+maxSessionRanks/4 {
				for _, r := range sortedSessionRanks(ranks)[maxSessionRanks:] {
					delete(ranks, r.id)
				}
				truncated = true
			}
			if len(batch.Rows) == 0 || after >= batch.Head {
				break
			}
		}
		order = sortedSessionRanks(ranks)
		if len(order) > maxSessionRanks {
			order = slices.Clone(order[:maxSessionRanks])
			truncated = true
		}
	}
	page := make([]changedSession, 0, limit)
	for _, r := range order[offset:min(len(order), offset+limit)] {
		e, ok, err := l.a.srv.Get(ctx, sessions, r.id)
		if err != nil {
			return nil, err
		}
		var s apppb.Session
		if !ok || e.Deleted || proto.Unmarshal(e.Data, &s) != nil || s.GetId() != r.id || !q.GetIncludeArchived() && s.GetUnlisted() != archived || !reaches(&s) {
			return nil, invalid("session listing changed; start over")
		}
		page = append(page, makeRow(&s, r.active))
	}
	batches := map[string]*windowBatch{}
	for _, c := range page {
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
	for _, c := range page {
		if err := l.addPending(ctx, c.s); err != nil {
			return nil, err
		}
		// Each entry costs its size plus a tag and a length prefix.
		n := proto.Size(c.s) + 6
		if size+n > state.DefaultLimits().MaxQueryResult-128 {
			break
		}
		out.Sessions = append(out.Sessions, c.s)
		size += n
	}
	out.Truncated = truncated
	end := offset + len(out.Sessions)
	out.Partial = end < len(order)
	if out.Partial && len(out.Sessions) == 0 {
		return nil, invalid("session exceeds the answer size limit")
	}
	if len(order) > 0 {
		if key == "" {
			key = l.a.localLists.save(sessionCursor{token: owner, local: order, archived: archived, truncated: truncated, includeArchived: q.GetIncludeArchived()})
		}
		out.PageCursor = position(key, offset)
		if out.Partial {
			out.NextCursor = position(key, end)
		}
	}
	return proto.Marshal(out)
}

func sortedSessionRanks(ranks map[string]int64) []sessionRank {
	order := make([]sessionRank, 0, len(ranks))
	for id, active := range ranks {
		order = append(order, sessionRank{id, active})
	}
	slices.SortFunc(order, func(x, y sessionRank) int { return cmp.Or(cmp.Compare(y.active, x.active), cmp.Compare(x.id, y.id)) })
	return order
}

func rankSession(ranks map[string]int64, e state.Row, archived bool, reaches func(*apppb.Session) bool, includeArchived bool) {
	var s apppb.Session
	if e.Deleted || proto.Unmarshal(e.Data, &s) != nil || s.GetId() != e.ID || !includeArchived && s.GetUnlisted() != archived || !reaches(&s) {
		delete(ranks, e.ID)
		return
	}
	ranks[e.ID] = max(s.GetCreatedMs(), s.GetActiveMs(), s.GetStoppedMs())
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
