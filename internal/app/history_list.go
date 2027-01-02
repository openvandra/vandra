package app

import (
	"cmp"
	"context"
	"os"
	"slices"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const historyListQuery = "history.list"

var (
	historyListMaxRows = maxListed
	historyListBudget  = state.DefaultLimits().MaxQueryResult - 16
)

// historyLister answers "history.list" for a token: the past agent sessions on
// this Node that the token's scope reaches, newest first and bounded in memory
// and response size.
type historyLister struct{ a *App }

func (l historyLister) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	t, ok := tokenFrom(ctx, peer)
	if !ok {
		return nil, forbidden()
	}
	if len(args) > 0 {
		var q apppb.ListHistory
		if err := proto.Unmarshal(args, &q); err != nil {
			return nil, invalid("malformed history query")
		}
	}
	scope := t.GetScope()
	var session *apppb.Session
	if s, ok := scope.GetKind().(*apppb.TokenScope_Session); ok {
		p, local, err := l.a.sessionOn(s.Session)
		if err != nil || !local {
			return proto.Marshal(&apppb.ListedHistory{Sessions: []*apppb.ListedPastSession{}})
		}
		stored, ok := l.a.storedSession(ctx, p.Session.String())
		if !ok {
			return proto.Marshal(&apppb.ListedHistory{Sessions: []*apppb.ListedPastSession{}})
		}
		session = stored
	}
	node := l.a.nodeURI()
	out := &apppb.ListedHistory{Sessions: []*apppb.ListedPastSession{}}
	kept := make([]*apppb.ListedPastSession, 0, min(historyListMaxRows, 64))
	oldestIdx := -1
	err := l.a.eachRow(ctx, history, func(row state.Row) error {
		p := &apppb.PastSession{}
		if proto.Unmarshal(row.Data, p) != nil || p.GetId() == "" {
			return nil
		}
		var bound *apppb.Session
		if p.GetSession() != "" {
			if s, ok := l.a.storedSession(ctx, p.GetSession()); ok {
				bound = s
			}
		}
		if !l.a.pastVisible(scope, session, p, bound) {
			return nil
		}
		checkout, branch := l.a.scopedPastRepoMeta(scope, session, p)
		item := &apppb.ListedPastSession{
			Id:        p.GetId(),
			Agent:     p.GetAgent(),
			Native:    p.GetNative(),
			Cwd:       p.GetCwd(),
			Title:     p.GetTitle(),
			UpdatedMs: p.GetUpdatedMs(),
			Checkout:  checkout,
			Home:      p.GetHome(),
			Gone:      p.GetGone(),
			Removed:   p.GetRemoved(),
			Branch:    branch,
			Node:      node,
		}
		if bound != nil {
			item.Session = bound.GetId()
			item.SessionUri = l.a.sessionURI(bound.GetId())
			item.Archived = bound.GetUnlisted()
		}
		if len(kept) < historyListMaxRows {
			kept = append(kept, item)
			if len(kept) == historyListMaxRows {
				oldestIdx = oldestPastIndex(kept)
			}
			return nil
		}
		out.Partial = true
		if earlierPast(item, kept[oldestIdx]) < 0 {
			kept[oldestIdx] = item
			oldestIdx = oldestPastIndex(kept)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(kept, earlierPast)
	size := 0
	for _, item := range kept {
		n := proto.Size(item) + 4
		if size+n > historyListBudget {
			out.Partial = true
			break
		}
		out.Sessions = append(out.Sessions, item)
		size += n
	}
	return proto.Marshal(out)
}

func earlierPast(x, y *apppb.ListedPastSession) int {
	return cmp.Or(cmp.Compare(y.GetUpdatedMs(), x.GetUpdatedMs()), cmp.Compare(x.GetId(), y.GetId()), cmp.Compare(x.GetNode(), y.GetNode()))
}

func oldestPastIndex(items []*apppb.ListedPastSession) int {
	oldest := 0
	for i := 1; i < len(items); i++ {
		if earlierPast(items[i], items[oldest]) > 0 {
			oldest = i
		}
	}
	return oldest
}

// pastInProject reports whether past session p belongs to projectDir:
// non-home, with an existing cwd resolving within projectDir (or a verified
// linked worktree of it), or a removed cwd whose recorded checkout is inside
// projectDir.
func (a *App) pastInProject(projectDir string, p *apppb.PastSession) bool {
	if p.GetHome() {
		return false
	}
	dir := realDir(projectDir)
	if cwd := p.GetCwd(); cwd != "" {
		if _, err := os.Lstat(cwd); err == nil {
			return a.pathInProject(projectDir, resolvedPath(cwd))
		}
		if within(dir, resolvedPath(cwd)) {
			return true
		}
	}
	return p.GetCheckout() != "" && within(dir, resolvedPath(p.GetCheckout()))
}

func (a *App) pastVisible(scope *apppb.TokenScope, session *apppb.Session, p *apppb.PastSession, bound *apppb.Session) bool {
	switch k := scope.GetKind().(type) {
	case *apppb.TokenScope_Network:
		return true
	case *apppb.TokenScope_Node:
		return k.Node.GetNode() == a.selfID()
	case *apppb.TokenScope_Project:
		if k.Project.GetNode() != a.selfID() || !a.pastInProject(k.Project.GetDir(), p) {
			return false
		}
		return bound == nil || inProject(bound, k.Project.GetDir())
	case *apppb.TokenScope_Session:
		return session != nil && bound != nil && bound.GetId() == session.GetId()
	}
	return false
}

// scopedPastRepoMeta redacts repository-wide checkout path and branch metadata
// for project- and session-scoped tokens when the checkout root falls outside
// the token's directory boundary (e.g. a monorepo subdirectory).
func (a *App) scopedPastRepoMeta(scope *apppb.TokenScope, session *apppb.Session, p *apppb.PastSession) (checkout, branch string) {
	switch k := scope.GetKind().(type) {
	case *apppb.TokenScope_Network, *apppb.TokenScope_Node:
		return p.GetCheckout(), p.GetBranch()
	case *apppb.TokenScope_Project:
		if p.GetCheckout() != "" && within(realDir(k.Project.GetDir()), resolvedPath(p.GetCheckout())) {
			return p.GetCheckout(), p.GetBranch()
		}
		return "", ""
	case *apppb.TokenScope_Session:
		if session != nil && session.GetCwd() != "" && p.GetCheckout() != "" && within(realDir(session.GetCwd()), resolvedPath(p.GetCheckout())) {
			return p.GetCheckout(), p.GetBranch()
		}
		return "", ""
	}
	return "", ""
}

func mergeHistory(answers [][]byte, unreachable []string) *apppb.ListedHistory {
	out := &apppb.ListedHistory{Sessions: []*apppb.ListedPastSession{}, Unreachable: unreachable}
	var all []*apppb.ListedPastSession
	for _, b := range answers {
		var l apppb.ListedHistory
		if proto.Unmarshal(b, &l) != nil {
			out.Partial = true
			continue
		}
		out.Partial = out.Partial || l.GetPartial()
		all = append(all, l.GetSessions()...)
	}
	slices.SortStableFunc(all, earlierPast)
	left := state.DefaultLimits().MaxQueryResult - 16 - unreachableSize(unreachable)
	for _, s := range all {
		left -= proto.Size(s) + 4
		if left < 0 {
			out.Partial = true
			break
		}
		out.Sessions = append(out.Sessions, s)
	}
	return out
}
