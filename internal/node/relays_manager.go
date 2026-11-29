package node

import (
	"maps"
	"slices"
	"sync"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/vandra/internal/app"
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
		m.shared = shared
		// Serialize publication with the setting so older lists cannot arrive last.
		if m.changed != nil {
			m.changed(slices.Clone(next))
		}
	}
	m.mu.Unlock()
	return m.RelaysInfo(), err
}
