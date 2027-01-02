package app

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const projectListQuery = "project.list"

var (
	errProjectBudgetReached = errors.New("project list budget reached")
	projectListBudget       = state.DefaultLimits().MaxQueryResult - 16
)

// projectLister answers "project.list" for a token: the non-hidden
// registered projects on this Node that the token's scope reaches.
type projectLister struct{ a *App }

func (l projectLister) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	t, ok := tokenFrom(ctx, peer)
	if !ok {
		return nil, forbidden()
	}
	var q apppb.ListProjects
	if len(args) > 0 {
		if err := proto.Unmarshal(args, &q); err != nil {
			return nil, invalid("malformed projects query")
		}
	}
	scope := t.GetScope()
	var session *apppb.Session
	if s, ok := scope.GetKind().(*apppb.TokenScope_Session); ok {
		p, local, err := l.a.sessionOn(s.Session)
		if err != nil || !local {
			return proto.Marshal(&apppb.ListedProjects{Projects: []*apppb.ListedProject{}})
		}
		stored, ok := l.a.storedSession(ctx, p.Session.String())
		if !ok {
			return proto.Marshal(&apppb.ListedProjects{Projects: []*apppb.ListedProject{}})
		}
		session = stored
	}
	node := l.a.nodeURI()
	budget := projectListBudget
	out := &apppb.ListedProjects{Projects: []*apppb.ListedProject{}}
	size := 0
	err := l.a.eachRow(ctx, projects, func(row state.Row) error {
		p := &apppb.Project{}
		if proto.Unmarshal(row.Data, p) != nil || p.GetPath() == "" {
			return nil
		}
		if p.GetHidden() && !q.GetIncludeHidden() {
			return nil
		}
		if !l.a.projectVisible(scope, session, p.GetPath()) {
			return nil
		}
		item := &apppb.ListedProject{
			Name:   filepath.Base(p.GetPath()),
			Cwd:    p.GetPath(),
			Node:   node,
			Hidden: p.GetHidden(),
		}
		n := proto.Size(item) + 4
		if size+n > budget {
			out.Partial = true
			return errProjectBudgetReached
		}
		out.Projects = append(out.Projects, item)
		size += n
		return nil
	})
	if err != nil && !errors.Is(err, errProjectBudgetReached) {
		return nil, err
	}
	slices.SortFunc(out.Projects, func(x, y *apppb.ListedProject) int {
		return strings.Compare(x.GetCwd(), y.GetCwd())
	})
	return proto.Marshal(out)
}

func (a *App) projectVisible(scope *apppb.TokenScope, session *apppb.Session, path string) bool {
	switch k := scope.GetKind().(type) {
	case *apppb.TokenScope_Network:
		return true
	case *apppb.TokenScope_Node:
		return k.Node.GetNode() == a.selfID()
	case *apppb.TokenScope_Project:
		return k.Project.GetNode() == a.selfID() && within(realDir(k.Project.GetDir()), realDir(path))
	case *apppb.TokenScope_Session:
		return session != nil && inProject(session, path)
	}
	return false
}

func mergeProjects(answers [][]byte, unreachable []string) *apppb.ListedProjects {
	out := &apppb.ListedProjects{Projects: []*apppb.ListedProject{}, Unreachable: unreachable}
	left := state.DefaultLimits().MaxQueryResult - 16 - unreachableSize(unreachable)
	for _, b := range answers {
		var l apppb.ListedProjects
		if proto.Unmarshal(b, &l) != nil {
			out.Partial = true
			continue
		}
		out.Partial = out.Partial || l.GetPartial()
		for _, p := range l.GetProjects() {
			left -= proto.Size(p) + 4
			if left < 0 {
				out.Partial = true
				return out
			}
			out.Projects = append(out.Projects, p)
		}
	}
	return out
}
