package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

type stubRemoveNodes struct {
	self        keywire.NodeID
	network     keywire.NetworkID
	clientCalls atomic.Int32
}

func (n *stubRemoveNodes) Self() (keywire.NetworkID, keywire.NodeID) { return n.network, n.self }
func (n *stubRemoveNodes) SelfName() string                          { return "Self" }
func (n *stubRemoveNodes) Others() []NodeInfo                        { return nil }
func (*stubRemoveNodes) Alone() bool                                 { return true }
func (*stubRemoveNodes) RosterVersion() uint64                       { return 0 }
func (n *stubRemoveNodes) Client(context.Context, keywire.NodeID) (*state.Client, error) {
	n.clientCalls.Add(1)
	return nil, errors.New("unreachable")
}

func TestPruneRemovedNodes(t *testing.T) {
	netID := keywire.NetworkID{9}
	selfNode := keywire.NodeID{1}
	goneNode := keywire.NodeID{2}
	offlineNode := keywire.NodeID{3}
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) {
		a.Secrets = filepath.Join(t.TempDir(), "secrets")
		a.Nodes = &stubRemoveNodes{network: netID, self: selfNode}
	})

	goneBridge := uri.NewID().String()
	keepBridge := uri.NewID().String()
	exitBridge := uri.NewID().String()
	f.must("provider.save", &apppb.SaveProvider{Id: goneBridge, Name: "Gone", Kind: apppb.ProviderKind_PROVIDER_KIND_BRIDGE, Node: goneNode.String(), Engine: "gate"})
	f.must("provider.save", &apppb.SaveProvider{Id: keepBridge, Name: "Keep", Kind: apppb.ProviderKind_PROVIDER_KIND_BRIDGE, Node: offlineNode.String(), Engine: "gate"})
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		b, err := proto.Marshal(&apppb.Provider{Id: exitBridge, Name: "Exit", Kind: apppb.ProviderKind_PROVIDER_KIND_BRIDGE, Node: goneNode.String(), ExitId: "exit-1", Engine: "gate"})
		if err != nil {
			return err
		}
		if err := tx.Put(providers, exitBridge, b); err != nil {
			return err
		}
		if err := putMessage(tx, bridgeOffers, goneNode.String(), &apppb.Engines{}); err != nil {
			return err
		}
		if err := putMessage(tx, bridgeOffers, offlineNode.String(), &apppb.Engines{}); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Write a per-session bridge key file for goneBridge.
	sessDir := filepath.Join(f.app.Secrets, sessionKeys)
	if err := os.MkdirAll(sessDir, 0o700); err != nil {
		t.Fatal(err)
	}
	sessKeyPath := filepath.Join(sessDir, "sess1."+goneBridge)
	if err := os.WriteFile(sessKeyPath, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Queue an outbox message addressed to a session on goneNode.
	msgID := uri.NewID().String()
	toURI := uri.URI{Kind: uri.KindSession, Network: uri.Network(netID), Node: uri.ID(goneNode), Session: uri.NewID()}.String()
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		now := time.Now()
		return f.app.saveMessage(tx, &apppb.Message{
			Id:        msgID,
			Session:   sidA,
			To:        toURI,
			Kind:      apppb.MessageKind_MESSAGE_KIND_MESSAGE,
			Status:    apppb.MessageStatus_MESSAGE_STATUS_QUEUED,
			CreatedMs: now.UnixMilli(),
			ExpiresMs: now.Add(time.Hour).UnixMilli(),
		})
	}); err != nil {
		t.Fatal(err)
	}
	f.app.mu.Lock()
	f.app.outbox[msgID] = time.Now().UnixMilli()
	f.app.mu.Unlock()

	present := map[keywire.NodeID]struct{}{
		selfNode:    {},
		offlineNode: {},
	}
	if err := f.app.PruneRemovedNodes(f.ctx, present); err != nil {
		t.Fatal(err)
	}

	rows := f.rows(providers)
	if _, ok := rows[goneBridge]; ok {
		t.Fatal("bridge to removed Node was not deleted")
	}
	if _, ok := rows[keepBridge]; !ok {
		t.Fatal("bridge to present offline Node was deleted")
	}
	if _, ok := rows[exitBridge]; !ok {
		t.Fatal("borrowed Exit bridge was deleted")
	}
	offers := f.rows(bridgeOffers)
	if _, ok := offers[goneNode.String()]; ok {
		t.Fatal("stale bridge-engines offer was not deleted")
	}
	if _, ok := offers[offlineNode.String()]; !ok {
		t.Fatal("present bridge-engines offer was deleted")
	}
	if _, err := os.Stat(sessKeyPath); !os.IsNotExist(err) {
		t.Fatalf("per-session bridge key file still exists: %v", err)
	}
	m, err := f.app.message(f.ctx, msgID)
	if err != nil {
		t.Fatal(err)
	}
	if m.GetStatus() != apppb.MessageStatus_MESSAGE_STATUS_FAILED || !strings.Contains(m.GetError(), "removed from the Network") {
		t.Fatalf("queued message not failed: %v %q", m.GetStatus(), m.GetError())
	}
}

func TestPruneRemovedNodesSkipsConcurrentSave(t *testing.T) {
	netID := keywire.NetworkID{9}
	selfNode := keywire.NodeID{1}
	goneNode := keywire.NodeID{2}
	liveNode := keywire.NodeID{3}
	var f *fixture
	replacedID := uri.NewID().String()
	sessKeyPath := ""
	f = newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) {
		a.Secrets = filepath.Join(t.TempDir(), "secrets")
		a.Nodes = &stubRemoveNodes{network: netID, self: selfNode}
		a.beforePruneDelete = func() {
			// Simulate a concurrent provider.save between scan and delete that
			// retargets replacedID to a live Node.
			f.must("provider.save", &apppb.SaveProvider{
				Id:     replacedID,
				Name:   "Retargeted",
				Kind:   apppb.ProviderKind_PROVIDER_KIND_BRIDGE,
				Node:   liveNode.String(),
				Engine: "gate",
			})
		}
	})

	f.must("provider.save", &apppb.SaveProvider{
		Id:     replacedID,
		Name:   "Gone",
		Kind:   apppb.ProviderKind_PROVIDER_KIND_BRIDGE,
		Node:   goneNode.String(),
		Engine: "gate",
	})
	sessDir := filepath.Join(f.app.Secrets, sessionKeys)
	if err := os.MkdirAll(sessDir, 0o700); err != nil {
		t.Fatal(err)
	}
	sessKeyPath = filepath.Join(sessDir, "sess1."+replacedID)
	if err := os.WriteFile(sessKeyPath, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}

	present := map[keywire.NodeID]struct{}{
		selfNode: {},
		liveNode: {},
	}
	if err := f.app.PruneRemovedNodes(f.ctx, present); err != nil {
		t.Fatal(err)
	}
	rows := f.rows(providers)
	raw, ok := rows[replacedID]
	if !ok {
		t.Fatal("concurrently replaced provider was deleted")
	}
	var p apppb.Provider
	if err := proto.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	if p.GetNode() != liveNode.String() {
		t.Fatalf("unexpected provider node: %s", p.GetNode())
	}
	if _, err := os.Stat(sessKeyPath); err != nil {
		t.Fatalf("session key for surviving replacement provider was deleted: %v", err)
	}
}

func TestPruneRemovedNodesPreservesKeysOnRollback(t *testing.T) {
	netID := keywire.NetworkID{9}
	selfNode := keywire.NodeID{1}
	goneNode := keywire.NodeID{2}
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) {
		a.Secrets = filepath.Join(t.TempDir(), "secrets")
		a.Nodes = &stubRemoveNodes{network: netID, self: selfNode}
	})

	putBridge := func() *apppb.Provider {
		id := uri.NewID().String()
		f.must("provider.save", &apppb.SaveProvider{
			Id:     id,
			Name:   id,
			Kind:   apppb.ProviderKind_PROVIDER_KIND_BRIDGE,
			Node:   goneNode.String(),
			Engine: "gate",
		})
		var p *apppb.Provider
		if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
			var err error
			p, err = loadProvider(tx, id)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return p
	}
	p1 := putBridge()
	p2 := putBridge()

	f.app.afterFirstPruneDelete = func() error {
		return errors.New("simulated batch failure")
	}
	present := map[keywire.NodeID]struct{}{selfNode: {}}
	if err := f.app.PruneRemovedNodes(f.ctx, present); err == nil {
		t.Fatal("expected PruneRemovedNodes to fail on simulated rollback")
	}
	// Both rows and both key files must survive the rolled-back batch.
	for _, p := range []*apppb.Provider{p1, p2} {
		var got *apppb.Provider
		if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
			var err error
			got, err = loadProvider(tx, p.GetId())
			return err
		}); err != nil || got.GetId() != p.GetId() {
			t.Fatalf("row %s lost on rollback: %v", p.GetId(), err)
		}
		if _, err := os.Stat(f.app.keyFile(p)); err != nil {
			t.Fatalf("key file for %s deleted on rollback: %v", p.GetId(), err)
		}
	}
}

func TestPruneRemovedNodesPreservesRecreatedBridgeSessionKey(t *testing.T) {
	netID := keywire.NetworkID{9}
	selfNode := keywire.NodeID{1}
	goneNode := keywire.NodeID{2}
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) {
		a.Secrets = filepath.Join(t.TempDir(), "secrets")
		a.Nodes = &stubRemoveNodes{network: netID, self: selfNode}
	})

	id := uri.NewID().String()
	f.must("provider.save", &apppb.SaveProvider{
		Id:     id,
		Name:   "Old Bridge",
		Kind:   apppb.ProviderKind_PROVIDER_KIND_BRIDGE,
		Node:   goneNode.String(),
		Engine: "gate",
	})
	var oldProv *apppb.Provider
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		var err error
		oldProv, err = loadProvider(tx, id)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	oldSessPath, err := f.app.sessionBridgeKey(oldProv, sidA)
	if err != nil {
		t.Fatal(err)
	}

	var recreated *apppb.Provider
	var newSessPath string
	var wantSess string
	// Between commit and session-key cleanup, recreate the bridge under the same
	// ID pointing at a live Node and write its new session key.
	f.app.beforeSessionKeyCleanup = func() {
		f.must("provider.save", &apppb.SaveProvider{
			Id:     id,
			Name:   "New Bridge",
			Kind:   apppb.ProviderKind_PROVIDER_KIND_BRIDGE,
			Node:   selfNode.String(),
			Engine: "gate",
		})
		if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
			var err error
			recreated, err = loadProvider(tx, id)
			return err
		}); err != nil {
			t.Errorf("load recreated: %v", err)
			return
		}
		p, err := f.app.sessionBridgeKey(recreated, sidA)
		if err != nil {
			t.Errorf("sessionBridgeKey recreated: %v", err)
			return
		}
		newSessPath = p
		b, err := os.ReadFile(p)
		if err != nil {
			t.Errorf("read recreated session key: %v", err)
			return
		}
		wantSess = string(b)
	}

	present := map[keywire.NodeID]struct{}{selfNode: {}}
	if err := f.app.PruneRemovedNodes(f.ctx, present); err != nil {
		t.Fatal(err)
	}
	if newSessPath == "" || newSessPath != oldSessPath {
		t.Fatalf("unexpected session key path: %q vs %q", newSessPath, oldSessPath)
	}
	// Old provider key file must be swept, while recreated provider's key file
	// and session key file must both survive.
	if _, err := os.Stat(f.app.keyFile(oldProv)); !os.IsNotExist(err) {
		t.Fatalf("old provider key file still exists: %v", err)
	}
	if _, err := os.Stat(f.app.keyFile(recreated)); err != nil {
		t.Fatalf("recreated provider key file lost: %v", err)
	}
	gotSess, err := os.ReadFile(newSessPath)
	if err != nil {
		t.Fatalf("recreated bridge session key deleted: %v", err)
	}
	if string(gotSess) != wantSess {
		t.Fatalf("recreated session key = %q, want %q", gotSess, wantSess)
	}
}

func TestOutboxFailsPersistedMessagesForRemovedNodeOnStartup(t *testing.T) {
	netID := keywire.NetworkID{9}
	selfNode := keywire.NodeID{1}
	goneNode := keywire.NodeID{2}
	stub := &stubRemoveNodes{network: netID, self: selfNode}

	// Use an unstarted App with openState so no background outboxLoop is
	// running yet when we seed and prune.
	a := New()
	a.Nodes = stub
	srv := openState(a, memStore())
	t.Cleanup(func() { _ = srv.Close() })
	ctx := t.Context()

	// Seed a valid sender session and a persisted queued message addressed to
	// the removed Node.
	msgID := uri.NewID().String()
	toURI := uri.URI{Kind: uri.KindSession, Network: uri.Network(netID), Node: uri.ID(goneNode), Session: uri.NewID()}.String()
	if err := srv.Update(ctx, func(tx state.Tx) error {
		if err := putMessage(tx, sessions, sidA, &apppb.Session{Id: sidA, Agent: "gate"}); err != nil {
			return err
		}
		now := time.Now()
		return a.saveMessage(tx, &apppb.Message{
			Id:        msgID,
			Session:   sidA,
			To:        toURI,
			Kind:      apppb.MessageKind_MESSAGE_KIND_MESSAGE,
			Status:    apppb.MessageStatus_MESSAGE_STATUS_QUEUED,
			CreatedMs: now.UnixMilli(),
			ExpiresMs: now.Add(time.Hour).UnixMilli(),
		})
	}); err != nil {
		t.Fatal(err)
	}

	// PruneRemovedNodes runs with an empty in-memory outbox (as in node.Run
	// before App.Run starts). The persisted row must still be QUEUED.
	present := map[keywire.NodeID]struct{}{selfNode: {}}
	if err := a.PruneRemovedNodes(ctx, present); err != nil {
		t.Fatal(err)
	}
	before, err := a.message(ctx, msgID)
	if err != nil {
		t.Fatal(err)
	}
	if before.GetStatus() != apppb.MessageStatus_MESSAGE_STATUS_QUEUED {
		t.Fatalf("expected row to remain QUEUED before outboxLoop starts, got %v", before.GetStatus())
	}

	// Start exactly one real production outboxLoop and verify it fails the
	// persisted message with zero Client calls and no further roster events.
	loopCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.outboxLoop(loopCtx)
	}()
	defer func() {
		cancel()
		<-done
	}()

	deadline := time.Now().Add(2 * time.Second)
	for {
		m, err := a.message(ctx, msgID)
		if err != nil {
			t.Fatal(err)
		}
		if m.GetStatus() == apppb.MessageStatus_MESSAGE_STATUS_FAILED {
			if !strings.Contains(m.GetError(), "removed from the Network") {
				t.Fatalf("unexpected error: %q", m.GetError())
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for outboxLoop to fail persisted message: status=%v", m.GetStatus())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if calls := stub.clientCalls.Load(); calls != 0 {
		t.Fatalf("outboxLoop attempted %d deliveries to removed Node", calls)
	}
}
