package node

import (
	"maps"
	"slices"
	"sync"

	"github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/app"
)

// relaysManager keeps the Network's relay list as this Node holds it, or
// the Node's own relays if given when it started.
type relaysManager struct {
	mu      sync.Mutex
	dir     string
	shared  app.SharedRelays
	fixed   bool
	changed func([]string)
	states  func() []keywire.RelayState
}

var _ app.Relays = (*relaysManager)(nil)

func newRelaysManager(dir string, fixed *[]string) (*relaysManager, error) {
	if fixed != nil {
		urls, err := ValidateRelays(*fixed)
		if err != nil {
			return nil, err
		}
		return &relaysManager{dir: dir, shared: app.SharedRelays{URLs: urls}, fixed: true}, nil
	}
	shared, err := loadRelays(dir)
	if err != nil {
		return nil, err
	}
	return &relaysManager{dir: dir, shared: shared}, nil
}

func (m *relaysManager) URLs() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.shared.URLs)
}

func (m *relaysManager) RelaysInfo() app.RelaysInfo {
	m.mu.Lock()
	info := app.RelaysInfo{URLs: slices.Clone(m.shared.URLs), Cloudflare: maps.Clone(m.shared.Cloudflare), Fixed: m.fixed}
	m.mu.Unlock()
	if m.states != nil {
		info.States = m.states()
	}
	return info
}

func (m *relaysManager) SharedRelays() (app.SharedRelays, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fixed {
		return app.SharedRelays{}, app.ErrRelaysFixed
	}
	return app.SharedRelays{URLs: slices.Clone(m.shared.URLs), Cloudflare: maps.Clone(m.shared.Cloudflare), ChangedMs: m.shared.ChangedMs}, nil
}

func (m *relaysManager) SetRelays(shared app.SharedRelays) (app.RelaysInfo, error) {
	m.mu.Lock()
	if m.fixed {
		m.mu.Unlock()
		return m.RelaysInfo(), app.ErrRelaysFixed
	}
	next, err := ValidateRelays(shared.URLs)
	shared.URLs = next
	shared.Cloudflare = maps.Clone(shared.Cloudflare)
	maps.DeleteFunc(shared.Cloudflare, func(url string, _ app.CloudflareSource) bool { return !slices.Contains(next, url) })
	if err == nil {
		err = saveRelays(m.dir, shared)
	}
	if err == nil {
		m.publishLocked(shared)
	}
	m.mu.Unlock()
	return m.RelaysInfo(), err
}

// follow takes the list of the Node supervising this Exit, which keeps it.
func (m *relaysManager) follow(urls []string) error {
	next, err := ValidateRelays(urls)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.publishLocked(app.SharedRelays{URLs: next})
	return nil
}

// publishLocked tells changed only of a new list of addresses: a newer
// revision may change no more than its metadata, and redialing for it
// would drop the Node's and its Exit's connections for nothing. It runs
// under mu so that an older list cannot arrive last.
func (m *relaysManager) publishLocked(shared app.SharedRelays) {
	same := slices.Equal(m.shared.URLs, shared.URLs)
	m.shared = shared
	if !same && m.changed != nil {
		m.changed(slices.Clone(shared.URLs))
	}
}
