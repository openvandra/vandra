package app

import (
	"context"
	"encoding/hex"
	"errors"
	"sync"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/app/internal/consensus"
	"github.com/openvandra/vandra/internal/app/internal/consensus/raft"
	"github.com/openvandra/vandra/internal/app/internal/group"
	"github.com/openvandra/vandra/internal/app/internal/plugin"
	"github.com/openvandra/vandra/internal/app/internal/registrar"
)

type blockedReads struct {
	registrar.Registrar
	wait chan struct{}
}

func (b blockedReads) Get(ctx context.Context, key string) (registrar.Entry, error) {
	select {
	case <-b.wait:
		return b.Registrar.Get(ctx, key)
	case <-ctx.Done():
		return registrar.Entry{}, ctx.Err()
	}
}

type blockedRecoveryTail struct {
	*raft.Plugin
	entered, release chan struct{}
}

func (p blockedRecoveryTail) PinTail() (uint64, func(uint64, int) ([]consensus.Entry, uint64, error)) {
	version, read := p.Plugin.PinTail()
	return version, func(from uint64, limit int) ([]consensus.Entry, uint64, error) {
		select {
		case p.entered <- struct{}{}:
		default:
		}
		<-p.release
		return read(from, limit)
	}
}

func TestPluginOfflineNarrowingBeforeReadIndex(t *testing.T) {
	f, cli := pluginFixture(t)
	p := loadedPlugins(t, f)
	in, err := plugin.LoadInstance(f.ctx, p.reg, "sticky")
	if err != nil {
		t.Fatal(err)
	}
	e, err := p.reg.Get(f.ctx, "instance/sticky")
	if err != nil {
		t.Fatal(err)
	}
	store := groupStore{f.app}
	cfg := group.Config{Self: 1, Network: "synthetic", Dir: t.TempDir(), Store: store, Clock: group.SystemClock(),
		LoadLocal: func(ctx context.Context) (map[string][]byte, error) { return store.load(ctx, group.LocalCollection) },
		Plugin:    func(h consensus.Host) consensus.Plugin { return raft.New(h, raft.LAN) }}
	g, err := group.New(f.ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	id, err := g.FormRaftID()
	if err != nil {
		t.Fatal(err)
	}
	epoch := consensus.Epoch{N: 1, Node: 1}
	if err = g.Form(f.ctx, epoch, []consensus.Member{{ID: 1, Raft: id, Role: consensus.Voter}}); err != nil {
		t.Fatal(err)
	}
	g.Stop()
	m := registrar.NewMachine(epoch)
	r := m.Apply(1, registrar.Proposal{Op: "install", Principal: "person", Command: registrar.Command{Kind: registrar.KindInstance, Key: e.Key, Value: e.Value, Instance: in.ID, Generation: in.Generation.String()}})
	if r.Err() != nil {
		t.Fatal(r.Err())
	}
	if err = store.Update(f.ctx, m.Save); err != nil {
		t.Fatal(err)
	}
	entered, release := make(chan struct{}, 1), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	cfg.Peers = func() []uint64 { return nil }
	cfg.RosterVersion = func() uint64 { return 0 }
	cfg.Exchange = func(context.Context, uint64, []byte) ([]byte, error) { return nil, group.ErrEvidence }
	cfg.Plugin = func(h consensus.Host) consensus.Plugin {
		return blockedRecoveryTail{raft.New(h, raft.LAN), entered, release}
	}
	g, err = group.New(f.ctx, cfg)
	if err == nil {
		err = g.Start()
	}
	if err != nil {
		t.Fatal(err)
	}
	b := blockedReads{g, make(chan struct{})}
	defer close(b.wait)
	f.app.plugins.Store(&plugins{manifests: p.manifests, reg: b, grants: &plugin.Grants{Registrar: b, Authority: g, Node: "synthetic"}})
	ctx, cancel := context.WithTimeout(f.ctx, 2*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func(node *group.Node) {
		_, err := node.PreviewRecovery(ctx, group.RecoveryRequest{Principal: "person", Op: "blocked", Force: true})
		result <- err
	}(g)
	select {
	case <-entered:
	case err := <-result:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	for method, body := range map[string]string{pluginRevoke: `{"instance":"sticky","permission":"content.read"}`, pluginDisable: `{"instance":"sticky"}`} {
		if _, err = f.app.CallAsDevice(ctx, cli, method, []byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err = f.app.PurgePlugin(ctx, keywire.Peer{Key: cli, Role: keywire.RoleMember}, "sticky"); err != nil {
		t.Fatal(err)
	}
	unblock()
	select {
	case err := <-result:
		if !errors.Is(err, group.ErrEvidence) {
			t.Fatal("stale preview", err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	g.Stop()
	g, err = group.New(f.ctx, cfg)
	if err == nil {
		err = g.Start()
	}
	if err != nil {
		t.Fatal(err)
	}
	defer g.Stop()
	for i := 0; i < 500 && !g.Fresh(); i++ {
		g.Tick()
	}
	if !g.Fresh() {
		t.Fatal("leadership barrier never completed")
	}
	if !g.Restricted(in.ID, in.Generation.String(), "", nil) || g.Watermark(in.ID, in.Generation.String(), "content.read", "synthetic") != 1 {
		t.Fatal("missing durable restriction")
	}
}

// A Node of a group keeps the ledger of what ran on it, across a restart.
func TestAGroupNodeKeepsItsOwnLedger(t *testing.T) {
	f, cli := pluginFixture(t)
	person := hex.EncodeToString(cli[:])
	now := time.Now().UnixMilli()
	command := registrar.Command{Kind: registrar.KindDispatch, Method: "plugin.tool", Call: "call", Key: "sticky", Generation: plugin.NewGeneration().String()}
	if _, err := loadedPlugins(t, f).local.Write(f.ctx, registrar.Proposal{Principal: person, Op: "run", At: now, Command: command}); err != nil {
		t.Fatal(err)
	}
	store := groupStore{f.app}
	g, err := group.New(f.ctx, group.Config{Self: 1, Network: "synthetic", Dir: t.TempDir(), Store: store, Clock: group.SystemClock(),
		LoadLocal: func(ctx context.Context) (map[string][]byte, error) { return store.load(ctx, group.LocalCollection) },
		Plugin:    func(h consensus.Host) consensus.Plugin { return raft.New(h, raft.LAN) }})
	if err != nil {
		t.Fatal(err)
	}
	defer g.Stop()
	id, err := g.FormRaftID()
	if err != nil {
		t.Fatal(err)
	}
	if err = g.Form(f.ctx, consensus.Epoch{N: 1, Node: 1}, []consensus.Member{{ID: 1, Raft: id, Role: consensus.Voter}}); err != nil {
		t.Fatal(err)
	}
	f.app.group.node.Store(g)
	if err = f.app.loadPlugins(f.ctx); err != nil {
		t.Fatal(err)
	}
	p := f.app.plugins.Load()
	if !g.Bound() || p.reg != registrar.Registrar(g) || p.local == nil {
		t.Fatal("a Node of a group has no ledger of its own")
	}
	if got, ok, err := p.local.Lookup(f.ctx, person, "run", now); err != nil || !ok || got.Result.Status != registrar.Unknown {
		t.Fatal(got, ok, err)
	}
}
