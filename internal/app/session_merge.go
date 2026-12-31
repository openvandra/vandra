package app

import (
	"cmp"
	"context"
	"slices"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func (s *sessionSource) read(b []byte) error {
	var page apppb.ListedSessions
	if err := proto.Unmarshal(b, &page); err != nil {
		return err
	}
	if len(page.GetSessions()) > maxListed || (len(page.GetSessions()) == 0 && page.GetPageCursor() != "") {
		return invalid("invalid session page")
	}
	s.rows, s.cursor, s.more = page.GetSessions(), page.GetPageCursor(), page.GetNextCursor() != ""
	s.truncated = page.GetTruncated() || (page.GetPartial() && !s.more)
	if s.cursor != "" {
		if _, _, err := splitPosition(s.cursor); err != nil {
			return err
		}
	}
	return nil
}

func earlierSession(x, y *apppb.ListedSession) int {
	return cmp.Or(cmp.Compare(y.GetActiveMs(), x.GetActiveMs()), cmp.Compare(x.GetId(), y.GetId()), cmp.Compare(x.GetUri(), y.GetUri()))
}

type sessionFetch func(context.Context, keywire.NodeID, []byte) ([]byte, error)

// Re-read from the first unconsumed rank on each Node. Never answer a
// continuation from a previous call's view of permissions or session data.
func (a *App) mergeSessions(ctx context.Context, saved sessionCursor, limit uint32, fetch sessionFetch, keep func(*apppb.ListedSession) bool) (*apppb.ListedSessions, error) {
	if limit == 0 || limit > maxListed {
		limit = maxListed
	}
	out := &apppb.ListedSessions{Unreachable: saved.unreachable, Truncated: saved.truncated}
	budget := state.DefaultLimits().MaxQueryResult - proto.Size(out) - 64
	for _, src := range saved.nodes {
		budget -= len(a.nodeLabel(src.node)) + 6
		out.Truncated = out.Truncated || src.truncated
	}
	batch := limit
	if keep != nil {
		batch = maxListed
	}
	for scanned := 0; len(out.Sessions) < int(limit) && scanned < maxListed; scanned++ {
		var next *sessionSource
		for i := range saved.nodes {
			src := &saved.nodes[i]
			if len(src.rows) == 0 && src.cursor != "" {
				args, err := proto.Marshal(&apppb.ListSessions{Limit: batch, Cursor: src.cursor, Archived: saved.archived, IncludeArchived: saved.includeArchived})
				if err != nil {
					return nil, err
				}
				call, cancel := context.WithTimeout(ctx, fanOutWait)
				b, err := fetch(call, src.node, args)
				cancel()
				if err == nil {
					err = src.read(b)
				}
				if err != nil {
					if a.isSelf(src.node) {
						return nil, err
					}
					out.Unreachable = append(out.Unreachable, a.nodeLabel(src.node))
					src.cursor = ""
					src.rows = nil
					continue
				}
				out.Truncated = out.Truncated || src.truncated
			}
			if len(src.rows) > 0 && (next == nil || earlierSession(src.rows[0], next.rows[0]) < 0) {
				next = src
			}
		}
		if next == nil {
			break
		}
		row := next.rows[0]
		if keep == nil || keep(row) {
			n := proto.Size(row) + 6
			if n > budget {
				if len(out.Sessions) == 0 {
					return nil, invalid("session exceeds the answer size limit")
				}
				break
			}
			budget -= n
			if keep != nil {
				u, err := uri.Parse(row.GetUri())
				if err != nil || keywire.NodeID(u.Node) != next.node {
					return nil, invalid("invalid session source")
				}
			}
			out.Sessions = append(out.Sessions, row)
		}
		next.rows = next.rows[1:]
		if len(next.rows) == 0 && !next.more {
			next.cursor = ""
		} else if next.cursor != "" {
			key, offset, err := splitPosition(next.cursor)
			if err != nil {
				return nil, err
			}
			next.cursor = position(key, offset+1)
		}
	}
	saved.nodes = slices.DeleteFunc(saved.nodes, func(s sessionSource) bool {
		if s.cursor != "" {
			return false
		}
		if len(s.rows) > 0 {
			out.Truncated = true
		}
		return true
	})
	if len(saved.nodes) > 0 {
		size := 0
		for i := range saved.nodes {
			src := &saved.nodes[i]
			src.rows = nil
			size += len(src.cursor) + 128
		}
		for _, name := range out.Unreachable {
			size += len(name) + 16
		}
		if size > state.DefaultLimits().MaxQueryResult {
			return nil, invalid("session cursor exceeds the size limit")
		}
		saved.unreachable, saved.truncated = out.Unreachable, out.Truncated
		out.Partial = true
		out.NextCursor = a.mergedLists.save(saved)
	}
	if proto.Size(out) > state.DefaultLimits().MaxQueryResult {
		return nil, invalid("session answer exceeds the size limit")
	}
	return out, nil
}
