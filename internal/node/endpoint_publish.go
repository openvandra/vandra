package node

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"

	"github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/nodekit"
	"github.com/openvandra/vandra/internal/app"
)

type endpointPublisher struct {
	id        identity
	dir       string
	log       *slog.Logger
	publisher nodekit.Publisher
	mu        sync.Mutex
	https     app.HTTPSInfo
	lan       app.LANInfo
	relays    []string
	app       keywire.Key
}

func newEndpointPublisher(dir string, id identity, log *slog.Logger) *endpointPublisher {
	p := &endpointPublisher{dir: dir, id: id, log: log}
	p.publisher.Node = id.Kit
	p.publisher.Failed = func(err error) { log.Error("publishing endpoints failed", "err", err) }
	return p
}

func (p *endpointPublisher) notify() {
	if err := p.refresh(); err != nil {
		p.log.Error("publishing endpoints failed", "err", err)
	}
}

func (p *endpointPublisher) setHTTPS(info app.HTTPSInfo) {
	p.mu.Lock()
	p.https = info
	p.mu.Unlock()
	p.notify()
}

func (p *endpointPublisher) setLAN(info app.LANInfo) {
	p.mu.Lock()
	p.lan = info
	p.mu.Unlock()
	p.notify()
}

func (p *endpointPublisher) setRelays(urls []string) {
	p.mu.Lock()
	p.relays = slices.Clone(urls)
	p.mu.Unlock()
	p.notify()
}

// refresh serializes file reads and Set so an older snapshot cannot replace
// one taken after a source changed.
func (p *endpointPublisher) refresh() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.refreshLocked()
}

func (p *endpointPublisher) setApp(key keywire.Key) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.app = key
	if err := p.refreshLocked(); err != nil {
		return err
	}
	return p.publisher.Flush()
}

func (p *endpointPublisher) refreshLocked() error {
	user, err := Endpoints(p.dir)
	if err != nil {
		return err
	}
	return p.publishLocked(user)
}

func (p *endpointPublisher) publishLocked(user []string) error {
	return p.publisher.Set(p.record(p.id.name(), user))
}

func (p *endpointPublisher) record(name string, user []string) nodekit.Record {
	return nodekit.Record{
		Self:      nodekit.Self{Name: name, Meta: nodeMeta(p.app)},
		Endpoints: nodeEndpoints(user, p.https, p.lan),
		Relays:    p.relays,
	}
}

func (p *endpointPublisher) renameAndAdvertise(name string, lan *lanManager) error {
	if err := p.rename(name); err != nil {
		return fmt.Errorf("rename Node: %w", err)
	}
	// LAN publication calls setLAN, so the endpoint lock must already be free.
	lan.changed()
	return nil
}

// rename keeps the same name through endpoint changes and restarts.
func (p *endpointPublisher) rename(name string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !identityOwner(p.id) {
		return app.ErrNetworkUnavailable
	}
	user, err := Endpoints(p.dir)
	if err != nil {
		return err
	}
	// Validate without waking the running publisher until the file is durable.
	rec := p.record(name, user)
	var check nodekit.Publisher
	if err := check.Set(rec); err != nil {
		return err
	}
	store := identityStore{dir: p.dir, name: &name}
	if err := store.Save(p.id.Kit.Identity); err != nil {
		return err
	}
	if err = p.publisher.Set(rec); err == nil {
		err = p.publisher.Flush()
	}
	if err != nil {
		store.name = &p.id.Name
		return errors.Join(err, p.publishLocked(user), store.Save(p.id.Kit.Identity))
	}
	p.id.Name = name
	return nil
}

// flush refreshes user settings before a joining Node pulls our record.
func (p *endpointPublisher) flush() error {
	if err := p.refresh(); err != nil {
		return err
	}
	return p.publisher.Flush()
}

func (p *endpointPublisher) run(ctx context.Context) {
	p.notify()
	p.publisher.Run(ctx)
}
