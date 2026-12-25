package node

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
)

// emptyStateExtension is a state extension carrying no collections, which a
// test client holds so it may open state streams to the Node: the Node
// serves state on service 16, and Conn.OpenExtensionStream needs the local
// Network to claim the service too.
func emptyStateExtension(t *testing.T) keywire.Extension {
	t.Helper()
	store, err := state.NewMemStore(state.DefaultMemLimits())
	if err != nil {
		t.Fatal(err)
	}
	st, err := state.Open(context.Background(), state.Options{Store: store})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st.Extension()
}

// testService is the extension a test client carries only to observe its
// own member connections, as the Node's presence extension observes
// theirs. It opens no streams; keywire no longer hands a dialer the
// connection it made, so a test learns of one through Connected.
const testService = 18

// connSink collects the member connections a Network makes or accepts, in
// the order they arrive, so a test can hold, watch and close them.
type connSink struct {
	ch chan *keywire.Conn
}

func newConnSink() *connSink { return &connSink{ch: make(chan *keywire.Conn, 512)} }

func (s *connSink) extension() keywire.Extension {
	return keywire.Extension{
		Service: testService,
		Serve:   func(_ *keywire.Conn, st *keywire.Stream) { st.Reset(1) },
		Connected: func(c *keywire.Conn, _ bool) {
			if c.Peer().Role != keywire.RoleGuest {
				s.ch <- c
			}
		},
	}
}

func (s *connSink) next(t *testing.T) *keywire.Conn {
	t.Helper()
	select {
	case c := <-s.ch:
		return c
	case <-time.After(5 * time.Second):
		t.Fatal("no member connection arrived")
		return nil
	}
}

// testSinks maps a test Network to the sink watching its connections, so
// helpers that take a *keywire.Network can reach its connections without
// threading the sink through every call. Each test's Networks are distinct
// pointers, so one global map serves them all.
var testSinks = struct {
	sync.Mutex
	m map[*keywire.Network]*connSink
}{m: map[*keywire.Network]*connSink{}}

func registerSink(n *keywire.Network, s *connSink) {
	testSinks.Lock()
	testSinks.m[n] = s
	testSinks.Unlock()
}

// connOf returns the next connection c made that no earlier call returned.
func connOf(t *testing.T, c *keywire.Network) *keywire.Conn {
	t.Helper()
	testSinks.Lock()
	s := testSinks.m[c]
	testSinks.Unlock()
	if s == nil {
		t.Fatal("Network has no connection sink")
	}
	return s.next(t)
}
