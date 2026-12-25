package app

import (
	"context"
	"slices"
	"strings"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/router"
	"google.golang.org/protobuf/proto"
)

const routerCheckQuery = "router.check"

func (a *App) checkRouter(ctx context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	m, err := decodePlugin[apppb.CheckRouter](args)
	if err != nil {
		return nil, err
	}
	c, err := a.routerCoverage(ctx, m.Binding)
	if err != nil {
		return nil, err
	}
	return proto.Marshal(c)
}

func (a *App) routerCoverage(ctx context.Context, binding string) (*apppb.RouterCoverage, error) {
	c := &apppb.RouterCoverage{}
	id, node, local := strings.Cut(binding, "@")
	if router.ValidID(id) {
		if local {
			c.Enabled = node == a.selfID() && a.Routers[id] != nil && a.inproc[id] == nil
		} else if a.inproc[id] != nil {
			r, _, _ := a.routerFor(ctx, id)
			c.Enabled = r != nil
		}
	}
	if !c.Enabled {
		var after uint64
		for {
			page, err := a.srv.Read(ctx, sessions, after, sessionPage, 4<<20)
			if err != nil {
				return nil, err
			}
			for _, row := range page.Rows {
				if !row.Deleted {
					c.Sessions = true
					return c, nil
				}
				after = row.Version
			}
			if !page.More || len(page.Rows) == 0 {
				break
			}
		}
	}
	return c, nil
}

func (a *App) coverageAt(ctx context.Context, node keywire.NodeID, binding string) (*apppb.RouterCoverage, error) {
	_, self := a.self()
	if node == self {
		return a.routerCoverage(ctx, binding)
	}
	cl, err := a.Nodes.Client(ctx, node)
	if err != nil {
		return nil, err
	}
	b, err := proto.Marshal(&apppb.CheckRouter{Binding: binding})
	if err != nil {
		return nil, err
	}
	b, err = cl.Query(ctx, routerCheckQuery, b)
	if err != nil {
		return nil, err
	}
	return decodePlugin[apppb.RouterCoverage](b)
}

func (a *App) checkRouterDefault(ctx context.Context, m *apppb.SaveRouter) error {
	table := len(m.Nodes) > 0
	if table && (m.Router != "" || !m.Confirm || len(m.Nodes) > maxRouterBindings) {
		return invalid("confirm the complete per-Node router table alone")
	}
	if !table && (m.Router == "" || m.Router == "manual") {
		return nil
	}
	_, self := a.self()
	nodes := map[string]keywire.NodeID{a.selfID(): self}
	if a.Nodes != nil {
		for _, n := range a.Nodes.Others() {
			nodes[uri.ID(n.ID).String()] = n.ID
		}
	}
	for node, binding := range m.Nodes {
		if _, ok := nodes[node]; !ok || binding == "" {
			return invalid("invalid router binding for Node " + node)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, syncTimeout)
	defer cancel()
	var missing []string
	for name, id := range nodes {
		binding := m.Router
		if table {
			binding = m.Nodes[name]
		}
		c, err := a.coverageAt(ctx, id, binding)
		if err != nil || !c.Enabled && (c.Sessions || table && binding != "" || !table && id == self) {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		slices.Sort(missing)
		return invalid("router unavailable on Nodes: " + strings.Join(missing, ", ") + ". Confirm local bindings as id@node in a table")
	}
	return nil
}
