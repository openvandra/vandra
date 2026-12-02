package node

import (
	"context"
	"log/slog"
	"slices"
	"sync"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/nodekit"
	"github.com/Bowl42/vandra/internal/app"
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
	return p.publisher.Set(nodekit.Record{
		Self:      nodekit.Self{Name: p.id.name(), Meta: nodeMeta(p.app)},
		Endpoints: nodeEndpoints(user, p.https, p.lan),
		Relays:    p.relays,
	})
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
