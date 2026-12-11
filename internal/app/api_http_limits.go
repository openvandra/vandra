package app

import (
	"net/netip"
	"sync"
	"time"
)

// Bad tokens: an address that presents maxBadTokens in a badWindow waits
// out the window. At most maxBadAddrs addresses are remembered; past that
// the one remembered longest is forgotten.
const (
	maxBadTokens = 10
	badWindow    = time.Minute
	maxBadAddrs  = 4096
)

type badTokens struct {
	mu    sync.Mutex
	addrs map[netip.Prefix]*badAddr
}

type badAddr struct {
	since time.Time
	count int
}

func newBadTokens() *badTokens { return &badTokens{addrs: map[netip.Prefix]*badAddr{}} }

// addrKey is what an address is counted as: an IPv6 one by its /64, which
// one machine is given whole.
func addrKey(ip netip.Addr) netip.Prefix {
	bits := 32
	if ip.Is6() {
		bits = 64
	}
	p, _ := ip.Prefix(bits)
	return p
}

// allowed says whether ip may present a token now.
func (b *badTokens) allowed(ip netip.Addr, now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	e := b.addrs[addrKey(ip)]
	return e == nil || now.Sub(e.since) >= badWindow || e.count < maxBadTokens
}

// failed counts a bad token from ip.
func (b *badTokens) failed(ip netip.Addr, now time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	k := addrKey(ip)
	e := b.addrs[k]
	if e != nil && now.Sub(e.since) >= badWindow {
		e.since, e.count = now, 0
	}
	if e == nil {
		if len(b.addrs) >= maxBadAddrs {
			b.forgetOldest(now)
		}
		e = &badAddr{since: now}
		b.addrs[k] = e
	}
	e.count++
}

// forgetOldest drops the addresses whose window passed, or else the one
// counted longest.
func (b *badTokens) forgetOldest(now time.Time) {
	var oldest netip.Prefix
	var at time.Time
	for k, e := range b.addrs {
		if now.Sub(e.since) >= badWindow {
			delete(b.addrs, k)
			continue
		}
		if at.IsZero() || e.since.Before(at) {
			oldest, at = k, e.since
		}
	}
	if len(b.addrs) >= maxBadAddrs {
		delete(b.addrs, oldest)
	}
}
