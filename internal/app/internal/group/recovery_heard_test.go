package group

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

type movedClock struct{ atomic.Int64 }

func (c *movedClock) Now() time.Duration { return time.Duration(c.Load()) }

// A Node heard from during a round is not missing from it, however long the
// rest of the round takes, by whichever way it was heard.
func TestRoundKeepsANodeHeardDuringIt(t *testing.T) {
	message := func(n *Node) { n.Recv(nodeB, envelope(kindInstalled, nil)) }
	query := func(n *Node) { _, _ = n.RecoveryQuery(context.Background(), nodeB, []byte("{}")) }
	for name, c := range map[string]struct {
		probed, later func(*Node)
	}{
		"silent":                          {},
		"message while probed":            {probed: message},
		"query while probed":              {probed: query},
		"query during another's evidence": {later: query},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newNet(t, nodeA, nodeB, laptop)
			w.form(voter(nodeA), voter(nodeB), voter(laptop))
			n, other := w.nodes[nodeA], w.nodes[laptop]
			clock := &movedClock{}
			n.cfg.Clock = clock
			n.cfg.Peers = func() []uint64 { return []uint64{nodeB, laptop} }
			other.cfg.Peers = func() []uint64 { return []uint64{nodeA} }
			for _, m := range []*Node{n, other} {
				m.cfg.LoadLocal = m.cfg.Store.(*memStore).LoadLocal
				m.publishApplied()
			}
			probed := false
			n.cfg.Exchange = func(ctx context.Context, to uint64, b []byte) ([]byte, error) {
				if to == nodeB {
					if !probed && c.probed != nil {
						c.probed(n)
						clock.Add(int64(2 * heardWithin))
					}
					probed = true
					<-ctx.Done()
					return nil, ctx.Err()
				}
				var q request
				if err := json.Unmarshal(b, &q); err != nil {
					return nil, err
				}
				if q.Kind == "audit" && c.later != nil {
					c.later(n)
				}
				return other.RecoveryQuery(ctx, nodeA, b)
			}
			p, err := n.PreviewRecovery(context.Background(), RecoveryRequest{Principal: "person", Op: "heard", Force: true})
			if c.probed == nil && c.later == nil {
				if _, missing := p.Missing[nodeB]; err != nil || !missing {
					t.Fatal("a silent Node is not missing", err, p.Missing)
				}
				return
			}
			if !errors.Is(err, ErrEvidence) {
				t.Fatal("left out a Node heard from during the round", err, p.Missing)
			}
		})
	}
}
