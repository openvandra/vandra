package app

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"hash"
	"net/netip"
	"slices"
	"sync"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

// exitConnIdle bounds how long an unused pooled Exit connection stays open
// before releasing its guest slot on the lending Exit.
var exitConnIdle = 2 * time.Minute

// exitPool keeps at most one active multiplexed keywire connection per Exit
// so concurrent bridged turns and queries share streams instead of exhausting
// the Exit's per-network guest connection limit.
type exitPool struct {
	mu      sync.Mutex
	probing bool
	quality map[[32]byte]*exitQuality
	conns   map[string]*exitPoolEntry
	dialing map[string]*exitDial
	dials   map[*exitDial]struct{}
	live    map[*exitPoolEntry]struct{}
}

type exitPoolEntry struct {
	quality     *exitQuality
	id          string
	via         string
	public      keywire.Key
	idleUntil   time.Time
	idleSince   time.Time
	fp          [32]byte
	policyFP    [32]byte
	conn        *keywire.Conn
	client      *state.Client
	expires     time.Time
	stopRefresh context.CancelFunc

	refs      int
	retired   bool
	closed    bool
	idleGen   uint64
	idleTimer *time.Timer
}

type exitDial struct {
	id       string
	fp       [32]byte
	policyFP [32]byte
	cancel   context.CancelFunc
	done     chan struct{}
	waiters  int
	aborted  bool
	// Set under pool.mu before done closes; read-only afterward.
	entry *exitPoolEntry
	err   error
}

type exitLease struct {
	quality *exitQuality
	via     string
	public  keywire.Key
	client  *state.Client
	reused  bool
	release func()
	evict   func()
}

func (e *exitPoolEntry) closeNow() {
	if e.stopRefresh != nil {
		e.stopRefresh()
	}
	_ = e.conn.Close()
}

func connDone(c *keywire.Conn) bool {
	select {
	case <-c.Done():
		return true
	default:
		return false
	}
}

func writeHashBytes(h hash.Hash, b []byte) {
	var n [binary.MaxVarintLen64]byte
	_, _ = h.Write(n[:binary.PutUvarint(n[:], uint64(len(b)))])
	_, _ = h.Write(b)
}

func writeHashStrings(h hash.Hash, list []string) {
	var n [binary.MaxVarintLen64]byte
	_, _ = h.Write(n[:binary.PutUvarint(n[:], uint64(len(list)))])
	for _, s := range list {
		writeHashBytes(h, []byte(s))
	}
}

func exitDialFingerprints(e *apppb.Exit, kp keywire.Keypair, allowed []netip.AddrPort) (fp, policyFP [32]byte) {
	sorted := slices.Clone(allowed)
	slices.SortFunc(sorted, netip.AddrPort.Compare)
	sorted = slices.Compact(sorted)
	ph := sha256.New()
	var n [binary.MaxVarintLen64]byte
	_, _ = ph.Write(n[:binary.PutUvarint(n[:], uint64(len(sorted)))])
	for _, at := range sorted {
		writeHashBytes(ph, []byte(at.String()))
	}
	copy(policyFP[:], ph.Sum(nil))

	h := sha256.New()
	writeHashBytes(h, e.Host.Network)
	writeHashBytes(h, e.Host.HostKey)
	writeHashStrings(h, e.Host.Endpoints)
	writeHashStrings(h, e.Host.Relays)
	writeHashBytes(h, e.Share)
	writeHashBytes(h, kp.Public[:])
	writeHashBytes(h, policyFP[:])
	copy(fp[:], h.Sum(nil))
	return fp, policyFP
}

func (a *App) exitDestination(ctx context.Context, id string) (e *apppb.Exit, addresses []string, err error) {
	err = a.update(ctx, func(tx state.Tx) error {
		var err error
		e, err = loadExit(tx, id)
		if err != nil {
			return err
		}
		addresses, err = loadExitDialAddresses(tx, id)
		return err
	})
	return e, addresses, err
}

func (a *App) acquireExit(ctx context.Context, id string) (*exitLease, error) {
	callCtx, finish, err := a.beginExitCall(ctx)
	if err != nil {
		return nil, err
	}
	e, addresses, err := a.exitDestination(callCtx, id)
	if err != nil {
		finish()
		return nil, err
	}
	if e.Removed || e.Host == nil {
		a.closeExitConn(id)
		finish()
		return nil, forbidden()
	}
	kp, err := a.exitKey(id)
	if err != nil {
		a.closeExitConn(id)
		finish()
		return nil, err
	}
	// Every reuse re-evaluates this Node's local dial policy; refreshed lender
	// addresses never grant an exception and always trigger a fresh dial.
	allowed, err := parseExitDialAddresses(addresses)
	if err != nil {
		a.closeExitConn(id)
		finish()
		return nil, err
	}
	fp, policyFP := exitDialFingerprints(e, kp, allowed)

	p := &a.exitPool
	p.mu.Lock()
	if a.exitOff.Load() {
		p.mu.Unlock()
		finish()
		return nil, exitUnavailable()
	}
	var toClose []*exitPoolEntry
	var toCancel []context.CancelFunc

	// Force-close any retired draining connections whose local policy changed.
	for live := range p.live {
		if live.id == id && live.retired && live.policyFP != policyFP && !live.closed {
			toClose = append(toClose, p.markClosedLocked(live))
		}
	}

	if entry := p.conns[id]; entry != nil {
		alive := !entry.closed && !connDone(entry.conn)
		expired := !entry.expires.IsZero() && !time.Now().Before(entry.expires)
		if alive && !expired && entry.fp == fp {
			entry.refs++
			stopIdleTimerLocked(entry)
			p.mu.Unlock()
			closeEntries(toClose)
			return a.newExitLease(entry, true, finish), nil
		}
		delete(p.conns, id)
		stopIdleTimerLocked(entry)
		entry.retired = true
		if !alive || expired || entry.policyFP != policyFP || entry.refs == 0 {
			if !entry.closed {
				toClose = append(toClose, p.markClosedLocked(entry))
			}
		}
	}

	d := p.dialing[id]
	startDial := false
	var dialCtx context.Context
	if d != nil && d.fp == fp {
		d.waiters++
	} else {
		if d != nil && d.policyFP != policyFP {
			d.aborted = true
			toCancel = append(toCancel, d.cancel)
		}
		var dialCancel context.CancelFunc
		dialCtx, dialCancel = context.WithCancel(context.Background())
		d = &exitDial{id: id, fp: fp, policyFP: policyFP, cancel: dialCancel, done: make(chan struct{}), waiters: 1}
		if p.dialing == nil {
			p.dialing = make(map[string]*exitDial)
		}
		if p.dials == nil {
			p.dials = make(map[*exitDial]struct{})
		}
		p.dialing[id] = d
		p.dials[d] = struct{}{}
		startDial = true
	}
	p.mu.Unlock()

	for _, cancel := range toCancel {
		cancel()
	}
	closeEntries(toClose)

	if startDial {
		go a.runExitDial(dialCtx, id, d, e, kp, addresses)
	}

	select {
	case <-d.done:
		if d.err != nil {
			finish()
			return nil, d.err
		}
		entry := d.entry
		if callCtx.Err() != nil {
			a.exitPool.releaseEntry(entry)
			finish()
			if a.exitOff.Load() {
				return nil, exitUnavailable()
			}
			return nil, callCtx.Err()
		}
		if connDone(entry.conn) {
			a.exitPool.releaseEntry(entry)
			finish()
			if a.exitOff.Load() {
				return nil, exitUnavailable()
			}
			if err := entry.conn.Err(); err != nil {
				return nil, err
			}
			return nil, keywire.ErrClosed
		}
		return a.newExitLease(entry, false, finish), nil

	case <-callCtx.Done():
		var closeAfter *exitPoolEntry
		cancelDial := false
		p.mu.Lock()
		select {
		case <-d.done:
			// runExitDial already transferred one ref to each waiter.
			if d.err == nil && d.entry != nil {
				closeAfter = p.releaseEntryLocked(d.entry)
			}
		default:
			d.waiters--
			if d.waiters == 0 {
				cancelDial = true
				if p.dialing[id] == d {
					delete(p.dialing, id)
				}
			}
		}
		p.mu.Unlock()
		if cancelDial {
			d.cancel()
		}
		if closeAfter != nil {
			closeAfter.closeNow()
		}
		finish()
		if a.exitOff.Load() {
			return nil, exitUnavailable()
		}
		return nil, callCtx.Err()
	}
}

func (a *App) runExitDial(dialCtx context.Context, id string, d *exitDial, e *apppb.Exit, kp keywire.Keypair, addresses []string) {
	defer d.cancel()
	p := &a.exitPool
	var quality *exitQuality
	if len(e.Host.Relays) > 1 {
		quality = p.qualityFor(d.fp)
	}
	c, path, err := dialExitRanked(dialCtx, e.Host, kp, e.Share, nil, addresses, quality)
	if err != nil {
		a.finishExitDialErr(id, d, err)
		return
	}

	cl, err := state.NewClient(c, state.ClientOptions{})
	if err != nil {
		_ = c.Close()
		a.finishExitDialErr(id, d, err)
		return
	}
	via := path.via
	if quality != nil && via != "" {
		a.applyExitAddresses(dialCtx, e, path.reach)
	} else {
		a.refreshExitAddresses(dialCtx, cl, e)
	}
	if connDone(c) {
		err := c.Err()
		if err == nil {
			err = keywire.ErrClosed
		}
		_ = c.Close()
		a.finishExitDialErr(id, d, err)
		return
	}
	var expires time.Time
	if tok, err := keywire.VerifyToken(e.Share, keywire.NetworkID(e.Host.Network), time.Now(), Domain); err == nil {
		expires = tok.Expires
	}

	p.mu.Lock()
	delete(p.dials, d)
	if d.aborted || d.waiters == 0 || a.exitOff.Load() || dialCtx.Err() != nil {
		if p.dialing[id] == d {
			delete(p.dialing, id)
		}
		switch {
		case a.exitOff.Load():
			d.err = exitUnavailable()
		case dialCtx.Err() != nil:
			d.err = dialCtx.Err()
		default:
			d.err = context.Canceled
		}
		close(d.done)
		p.mu.Unlock()
		_ = c.Close()
		return
	}
	refreshCtx, stopRefresh := context.WithCancel(context.Background())
	// Transfer one reference directly to each waiting caller before waking them.
	entry := &exitPoolEntry{
		quality:     quality,
		id:          id,
		via:         via,
		public:      kp.Public,
		fp:          d.fp,
		policyFP:    d.policyFP,
		conn:        c,
		client:      cl,
		expires:     expires,
		stopRefresh: stopRefresh,
		refs:        d.waiters,
	}
	if p.live == nil {
		p.live = make(map[*exitPoolEntry]struct{})
	}
	p.live[entry] = struct{}{}
	var toClose []*exitPoolEntry
	if p.dialing[id] == d {
		delete(p.dialing, id)
		if p.conns == nil {
			p.conns = make(map[string]*exitPoolEntry)
		}
		if old := p.conns[id]; old != nil {
			delete(p.conns, id)
			stopIdleTimerLocked(old)
			old.retired = true
			if old.refs == 0 && !old.closed {
				toClose = append(toClose, p.markClosedLocked(old))
			}
		}
		if len(p.conns) >= maxExits {
			if victim := p.evictOneLocked(); victim != nil {
				toClose = append(toClose, victim)
			}
		}
		p.conns[id] = entry
		a.noteExitVia(id, via)
	} else {
		entry.retired = true
	}
	d.entry = entry
	close(d.done)
	p.mu.Unlock()

	closeEntries(toClose)
	a.watchExit(refreshCtx, entry, e)
}

func (a *App) watchExit(refreshCtx context.Context, entry *exitPoolEntry, e *apppb.Exit) {
	go a.exitAddressesLoop(refreshCtx, entry.client, e)
	if entry.quality != nil && entry.via != "" {
		go a.monitorExit(refreshCtx, entry, e.Host.Relays, entry.quality)
	}
	go func() {
		<-entry.conn.Done()
		entry.stopRefresh()
		a.exitPool.onConnClosed(entry)
	}()
}

func (a *App) finishExitDialErr(id string, d *exitDial, err error) {
	p := &a.exitPool
	p.mu.Lock()
	delete(p.dials, d)
	if p.dialing[id] == d {
		delete(p.dialing, id)
	}
	if a.exitOff.Load() {
		err = exitUnavailable()
	}
	d.err = err
	close(d.done)
	p.mu.Unlock()
}

func (a *App) newExitLease(entry *exitPoolEntry, reused bool, finish func()) *exitLease {
	var once sync.Once
	return &exitLease{
		quality: entry.quality,
		client:  entry.client,
		via:     entry.via,
		public:  entry.public,
		reused:  reused,
		release: func() {
			once.Do(func() {
				a.exitPool.releaseEntry(entry)
				finish()
			})
		},
		evict: func() {
			a.exitPool.evictEntry(entry)
		},
	}
}

func (p *exitPool) releaseEntry(entry *exitPoolEntry) {
	p.mu.Lock()
	toClose := p.releaseEntryLocked(entry)
	p.mu.Unlock()
	if toClose != nil {
		toClose.closeNow()
	}
}

func (p *exitPool) releaseEntryLocked(entry *exitPoolEntry) *exitPoolEntry {
	if entry.refs > 0 {
		entry.refs--
	}
	if entry.refs > 0 || entry.closed {
		return nil
	}
	if entry.retired || connDone(entry.conn) {
		if p.conns[entry.id] == entry {
			delete(p.conns, entry.id)
		}
		entry.retired = true
		return p.markClosedLocked(entry)
	}
	entry.idleSince = time.Now()
	entry.idleUntil = entry.idleSince.Add(exitConnIdle)
	p.armIdleLocked(entry)
	return nil
}

func (p *exitPool) armIdleLocked(entry *exitPoolEntry) {
	entry.idleGen++
	gen := entry.idleGen
	entry.idleTimer = time.AfterFunc(time.Until(entry.idleUntil), func() { p.expireIdle(entry, gen) })
}

// evictEntry retires this specific connection instance from the pool so the
// next caller dials fresh, without disturbing a newer replacement or killing
// unrelated streams still running on it.
func (p *exitPool) evictEntry(entry *exitPoolEntry) {
	p.mu.Lock()
	if p.conns[entry.id] == entry {
		delete(p.conns, entry.id)
	}
	stopIdleTimerLocked(entry)
	entry.retired = true
	var toClose *exitPoolEntry
	if !entry.closed && (entry.refs == 0 || connDone(entry.conn)) {
		toClose = p.markClosedLocked(entry)
	}
	p.mu.Unlock()
	if toClose != nil {
		toClose.closeNow()
	}
}

func (p *exitPool) expireIdle(entry *exitPoolEntry, gen uint64) {
	p.mu.Lock()
	if entry.closed || entry.refs > 0 || entry.idleGen != gen || p.conns[entry.id] != entry {
		p.mu.Unlock()
		return
	}
	delete(p.conns, entry.id)
	entry.retired = true
	toClose := p.markClosedLocked(entry)
	p.mu.Unlock()
	toClose.closeNow()
}

func (p *exitPool) onConnClosed(entry *exitPoolEntry) {
	p.mu.Lock()
	if p.conns[entry.id] == entry {
		delete(p.conns, entry.id)
	}
	entry.retired = true
	p.markClosedLocked(entry)
	p.mu.Unlock()
}

func (p *exitPool) markClosedLocked(entry *exitPoolEntry) *exitPoolEntry {
	stopIdleTimerLocked(entry)
	entry.closed = true
	delete(p.live, entry)
	return entry
}

func (p *exitPool) evictOneLocked() *exitPoolEntry {
	var chosen *exitPoolEntry
	for _, entry := range p.conns {
		if entry.refs == 0 {
			chosen = entry
			break
		}
		if chosen == nil {
			chosen = entry
		}
	}
	if chosen == nil {
		return nil
	}
	delete(p.conns, chosen.id)
	stopIdleTimerLocked(chosen)
	chosen.retired = true
	if chosen.refs == 0 && !chosen.closed {
		return p.markClosedLocked(chosen)
	}
	return nil
}

func stopIdleTimerLocked(entry *exitPoolEntry) {
	if entry.idleTimer != nil {
		entry.idleTimer.Stop()
		entry.idleTimer = nil
	}
}

func closeEntries(entries []*exitPoolEntry) {
	for _, entry := range entries {
		entry.closeNow()
	}
}

func (a *App) closeExitConn(id string) {
	p := &a.exitPool
	p.mu.Lock()
	delete(p.dialing, id)
	var cancels []context.CancelFunc
	for d := range p.dials {
		if d.id == id {
			d.aborted = true
			cancels = append(cancels, d.cancel)
		}
	}
	delete(p.conns, id)
	var toClose []*exitPoolEntry
	for entry := range p.live {
		if entry.id == id && !entry.closed {
			entry.retired = true
			toClose = append(toClose, p.markClosedLocked(entry))
		}
	}
	p.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
	closeEntries(toClose)
}

func (a *App) closeExitConns() {
	p := &a.exitPool
	p.mu.Lock()
	clear(p.dialing)
	var cancels []context.CancelFunc
	for d := range p.dials {
		d.aborted = true
		cancels = append(cancels, d.cancel)
	}
	clear(p.conns)
	var toClose []*exitPoolEntry
	for entry := range p.live {
		if !entry.closed {
			entry.retired = true
			toClose = append(toClose, p.markClosedLocked(entry))
		}
	}
	p.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
	closeEntries(toClose)
}
