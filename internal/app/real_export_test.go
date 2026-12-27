//go:build bridgereal

package app

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"sync"
	"testing"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// RealNode runs an App as a Node does, for tests of real agents from
// outside the package, with no keywire.
type RealNode struct {
	t     *testing.T
	ctx   context.Context
	dir   string
	store *state.MemStore
	srv   *state.State
	App   *App
	stop  func(cause error)
	// nodes, for one of a pair, reaches the other.
	nodes *testNodes
}

// NewRealNode runs a Node keeping its files under dir.
func NewRealNode(t *testing.T, ctx context.Context, dir string, offered ...Offered) *RealNode {
	n := &RealNode{t: t, ctx: ctx, dir: dir, store: memStore()}
	n.start(offered)
	return n
}

func (n *RealNode) start(offered []Offered) {
	a := New(offered...)
	n.srv = openState(a, n.store)
	a.Scratch = filepath.Join(n.dir, "scratch")
	a.Worktrees = filepath.Join(n.dir, "worktrees")
	a.Secrets = filepath.Join(n.dir, "secrets")
	a.Uploads = filepath.Join(n.dir, "uploads")
	a.LedgerCache = filepath.Join(n.dir, "ledger")
	a.Browser = filepath.Join(n.dir, "browser")
	if n.nodes != nil {
		a.Nodes = n.nodes
	}
	n.App = a
	ctx, stop := context.WithCancelCause(n.ctx)
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()
	var once sync.Once
	n.stop = func(cause error) {
		once.Do(func() {
			stop(cause)
			if err := <-done; !errors.Is(err, context.Canceled) {
				n.t.Errorf("the Node stopped with %v", err)
			}
		})
	}
	n.t.Cleanup(func() { n.stop(nil) })
}

// NewRealNodePair runs two Nodes of one Network, "one" and "two", each
// reaching the other over the keywire.
func NewRealNodePair(t *testing.T, ctx context.Context, dirOne, dirTwo string, offerOne, offerTwo []Offered) (one, two *RealNode) {
	pair := newNodePair(t)
	n1, n2 := pair.nodes()
	one = &RealNode{t: t, ctx: ctx, dir: dirOne, store: memStore(), nodes: n1}
	two = &RealNode{t: t, ctx: ctx, dir: dirTwo, store: memStore(), nodes: n2}
	one.start(offerOne)
	two.start(offerTwo)
	// Keep the role feeds alive until both apps have stopped, including
	// when wiring fails. Use the current stop after a possible Restart.
	defer t.Cleanup(func() { one.stop(nil); two.stop(nil) })
	pair.wire(n1, n2, one.srv, two.srv)
	return one, two
}

// SetDown makes the other Node of the pair unreachable from this one, or,
// with false, reachable again and its waiting messages tried at once.
func (n *RealNode) SetDown(down bool) {
	n.nodes.setDown(down)
	if !down {
		signal(n.App.outboxPoke)
	}
}

// SessionURI is how other sessions name session id.
func (n *RealNode) SessionURI(id string) string { return n.App.sessionURI(id) }

// Restart stops the Node with cause and starts the next on its store.
func (n *RealNode) Restart(cause error, offered ...Offered) {
	n.stop(cause)
	n.start(offered)
}

// Stop stops the Node with cause.
func (n *RealNode) Stop(cause error) { n.stop(cause) }

// Do runs command name as the owner.
func (n *RealNode) Do(name string, m proto.Message) error {
	payload, err := proto.Marshal(m)
	if err != nil {
		return err
	}
	if isArchiveCommand(name) {
		return n.App.archiveCommand(n.ctx, state.UnlockedCall{Name: name, Payload: payload, Peer: keywire.Peer{Role: keywire.RoleMember}})
	}
	if name == "session.update" {
		return n.App.updateCommandUnlocked(n.ctx, state.UnlockedCall{Name: name, Payload: payload, Peer: keywire.Peer{Role: keywire.RoleMember}})
	}
	h := n.App.commands()[name]
	return n.srv.Update(n.ctx, func(tx state.Tx) error {
		return h(n.ctx, state.Call{Payload: payload, Tx: tx, Peer: keywire.Peer{Role: keywire.RoleMember}})
	})
}

func (n *RealNode) rows(collection string) [][]byte {
	n.t.Helper()
	page, err := n.srv.Read(n.ctx, collection, 0, 1000, 8<<20)
	if err != nil {
		n.t.Fatal(err)
	}
	var out [][]byte
	for _, e := range page.Rows {
		if !e.Deleted {
			out = append(out, e.Data)
		}
	}
	return out
}

// Sessions are the Node's sessions.
func (n *RealNode) Sessions() []*apppb.Session {
	n.t.Helper()
	var out []*apppb.Session
	for _, b := range n.rows(sessions) {
		s := &apppb.Session{}
		if err := proto.Unmarshal(b, s); err != nil {
			n.t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

// Session is session id, nil if there is none.
func (n *RealNode) Session(id string) *apppb.Session {
	for _, s := range n.Sessions() {
		if s.GetId() == id {
			return s
		}
	}
	return nil
}

func items(t *testing.T, entries [][]byte) []*apppb.Item {
	t.Helper()
	var out []*apppb.Item
	for _, b := range entries {
		it := &apppb.Item{}
		if err := proto.Unmarshal(b, it); err != nil {
			t.Fatal(err)
		}
		out = append(out, it)
	}
	return out
}

// Items are session id's transcript items.
func (n *RealNode) Items(id string) []*apppb.Item {
	n.t.Helper()
	if _, err := n.App.transcripts.refresh(n.ctx, id); err != nil {
		n.t.Fatal(err)
	}
	page, err := n.App.transcripts.ReadLog(n.ctx, keywire.Peer{}, transcript(id), 0, 100000, 64<<20)
	if err != nil {
		n.t.Fatal(err)
	}
	return items(n.t, page.Entries)
}

// Live are session id's live items.
func (n *RealNode) Live(id string) []*apppb.Item { return n.App.liveLogs.held(id) }

// Turn is session id's turn number i, nil if there is none.
func (n *RealNode) Turn(id string, i int64) *apppb.Turn {
	n.t.Helper()
	var r *apppb.Turn
	if err := n.srv.Update(n.ctx, func(tx state.Tx) error {
		var err error
		r, _, err = loadTurn(tx, id, turnID(i))
		if isNotFound(err) {
			return nil
		}
		return err
	}); err != nil {
		n.t.Fatal(err)
	}
	return r
}

// Queue is session id's queue, in order.
func (n *RealNode) Queue(id string) []*apppb.QueuedMessage {
	n.t.Helper()
	var out []*apppb.QueuedMessage
	if err := n.srv.Update(n.ctx, func(tx state.Tx) error {
		q, err := loadQueue(tx, id)
		if err == nil {
			out, err = q.entries()
		}
		return err
	}); err != nil {
		n.t.Fatal(err)
	}
	return out
}

// Messages are the messages sessions sent.
func (n *RealNode) Messages() []*apppb.Message {
	n.t.Helper()
	var out []*apppb.Message
	for _, b := range n.rows(messages) {
		m := &apppb.Message{}
		if err := proto.Unmarshal(b, m); err != nil {
			n.t.Fatal(err)
		}
		out = append(out, m)
	}
	return out
}

// Requests are the requests waiting for the user.
func (n *RealNode) Requests() []*apppb.Request {
	n.t.Helper()
	var out []*apppb.Request
	for _, b := range n.rows(requests) {
		r := &apppb.Request{}
		if err := proto.Unmarshal(b, r); err != nil {
			n.t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

// RealMessages serves the bridge front for tests using a real agent engine.
func RealMessages(w http.ResponseWriter, r *http.Request, body []byte, answer func(context.Context, *apppb.BridgeTurn, func(*apppb.BridgeEvent) error) error) {
	anthropicMessages(w, r, body, answer)
}
