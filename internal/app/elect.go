package app

import (
	"bytes"
	"context"
	"sync"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// A chore done once for the whole Network, such as updating the relay
// Worker, falls to one Node: among this Node and the others it reaches now
// that are ready to do it, the one running the newest build, at a tie the
// lowest Node id. Each Node works it out from what the others tell it, so
// that those reaching one another agree without voting. Nodes split apart
// may each elect one, so chores must be safe to repeat.
const (
	buildQuery = "node.build"
	maxChore   = 64
)

// chores tell, by name, what a Node holds to do each chore: empty if it
// cannot. Nodes stand only with those ready with the same, so that a Node
// with an older copy of what the chore needs stands apart.
var chores = map[string]func(*App) string{
	workerChore: (*App).workerReady,
}

func (a *App) ready(chore string) string {
	if f, ok := chores[chore]; ok {
		return f(a)
	}
	return ""
}

// candidate is a Node standing in an election.
type candidate struct {
	node  keywire.NodeID
	built int64
}

// ahead tells whether x is elected over y.
func ahead(x, y candidate) bool {
	return x.built > y.built || x.built == y.built && bytes.Compare(x.node[:], y.node[:]) < 0
}

// elected picks the leader among cs, which is not empty.
func elected(cs []candidate) candidate {
	best := cs[0]
	for _, c := range cs[1:] {
		if ahead(c, best) {
			best = c
		}
	}
	return best
}

// leads tells whether this Node is elected for chore among those of the
// Network it reaches now and that are ready as it is. A Node not ready
// leads nothing; one that cannot be reached, does not answer or is not
// ready stands down.
func (a *App) leads(ctx context.Context, chore string) bool {
	mine := a.ready(chore)
	if mine == "" {
		return false
	}
	_, self := a.Nodes.Self()
	cs := []candidate{{node: self, built: a.Build}}
	ask := mustMarshal(&apppb.GetNodeBuild{Chore: chore})
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, n := range a.Nodes.Others() {
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(ctx, syncTimeout)
			defer cancel()
			cl, err := a.Nodes.Client(ctx, n.ID)
			if err != nil {
				return
			}
			b, err := cl.Query(ctx, buildQuery, ask)
			m := &apppb.NodeBuild{}
			if err != nil || proto.Unmarshal(b, m) != nil || m.GetBuilt() < 0 || m.GetReady() != mine {
				return
			}
			mu.Lock()
			defer mu.Unlock()
			cs = append(cs, candidate{node: n.ID, built: m.GetBuilt()})
		})
	}
	wg.Wait()
	return elected(cs).node == self
}

type buildTeller struct{ a *App }

func (q buildTeller) Query(_ context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	if !q.a.networkNode(peer) {
		return nil, &state.Rejection{Code: "forbidden", Message: "only the Network's Nodes elect"}
	}
	m := &apppb.GetNodeBuild{}
	if proto.Unmarshal(args, m) != nil || len(m.GetChore()) > maxChore {
		return nil, invalid("malformed query")
	}
	return proto.Marshal(&apppb.NodeBuild{Built: q.a.Build, Ready: q.a.ready(m.GetChore())})
}
